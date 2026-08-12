// Package registry construit les objets du domaine et les adapters
// d'infrastructure à partir de la configuration YAML chargée
// (cf. PLAN.md §Phase 0 : la configuration est la source des projets/agents/
// backends, qui ne sont pas persistés en base).
package registry

import (
	"context"
	"fmt"
	"time"

	"edecan/internal/auth"
	"edecan/internal/config"
	"edecan/internal/core/model"
	"edecan/internal/core/port"
	"edecan/internal/i18n"
	"edecan/internal/infra/attachment"
	"edecan/internal/infra/llm"
	"edecan/internal/infra/ticket/gitea"
	"edecan/internal/infra/ticket/github"
)

// Registry regroupe les objets domaine et adapters dérivés de la
// configuration, prêts à être injectés dans la couche service.
type Registry struct {
	Projects       []model.Project
	ProjectByID    map[model.ProjectID]model.Project
	Agents         map[model.AgentID]model.Agent
	ChatAgents     map[model.AgentID]port.ChatAgent
	TicketBackends map[model.TicketBackendID]port.TicketBackend
	// TicketPolicies porte, par backend, les réglages de création de tickets
	// dérivés de la configuration : modèles de tickets proposés et tags
	// systématiques (cf. model.TicketPolicy).
	TicketPolicies map[model.TicketBackendID]model.TicketPolicy
	Personas       model.Personas
	AuthManager    *auth.Manager
}

// BuildOption configure un aspect optionnel du registre.
type BuildOption func(*buildOptions)

type buildOptions struct {
	media port.ToolMediaStore
}

// WithToolMediaStore branche, sur chaque agent construit, le stockage des
// médias renvoyés par les outils MCP. Il est fourni par l'appelant plutôt que
// construit ici : il s'appuie sur la base de données, que le registre ne
// connaît pas (cf. cmd/edecan/main.go).
func WithToolMediaStore(media port.ToolMediaStore) BuildOption {
	return func(o *buildOptions) {
		o.media = media
	}
}

// Build construit le Registry depuis cfg. Échoue fail-fast si un IdP est
// inaccessible (découverte OIDC) ou si un provider LLM est inconnu — edecán
// ne doit jamais démarrer avec une configuration partiellement utilisable.
func Build(ctx context.Context, cfg *config.Config, funcs ...BuildOption) (*Registry, error) {
	opts := &buildOptions{}
	for _, fn := range funcs {
		fn(opts)
	}

	r := &Registry{
		ProjectByID:    make(map[model.ProjectID]model.Project, len(cfg.Projects)),
		Agents:         make(map[model.AgentID]model.Agent, len(cfg.Agents)),
		ChatAgents:     make(map[model.AgentID]port.ChatAgent, len(cfg.Agents)),
		TicketBackends: make(map[model.TicketBackendID]port.TicketBackend, len(cfg.TicketBackends)),
		TicketPolicies: make(map[model.TicketBackendID]model.TicketPolicy, len(cfg.TicketBackends)),
	}

	// Les modèles de tickets sont référencés par nom depuis les backends et
	// les personas — la validation de la config garantit que chaque référence
	// existe (cf. config.Validate). Le libellé d'affichage se replie sur le
	// nom, pour que les consommateurs n'aient jamais à gérer un label vide.
	templates := make(map[string]model.TicketTemplate, len(cfg.TicketTemplates))
	for _, t := range cfg.TicketTemplates {
		label := t.Label
		if label.Empty() {
			label = i18n.Static(t.Name)
		}
		templates[t.Name] = model.TicketTemplate{Name: t.Name, Label: label, Body: t.Body, Tags: t.Tags}
	}

	for _, a := range cfg.Agents {
		agent := agentFromConfig(a)
		r.Agents[agent.ID] = agent

		client, err := llm.NewClient(ctx, agent, a.APIKey)
		if err != nil {
			return nil, fmt.Errorf("construction du client LLM pour l'agent %q: %w", a.Name, err)
		}

		// Les serveurs MCP ne sont pas résolus ici : ils sont lus sur le
		// model.Agent de chaque appel (l'appelant y ajoute ceux des personas
		// correspondantes) et chaque session de chat établit sa propre
		// connexion à la demande (cf. llm.ChatAgent), pour que le templating
		// de leurs en-têtes (cf. port.MCPIdentity) puisse réellement scoper
		// les ressources par session. La joignabilité d'un serveur MCP n'est
		// donc pas vérifiée fail-fast au démarrage — une erreur de connexion
		// remonte au premier message d'une session qui en a besoin.
		agentOpts := []llm.ChatAgentOption{}
		if opts.media != nil {
			agentOpts = append(agentOpts, llm.WithToolMediaStore(opts.media))
		}

		r.ChatAgents[agent.ID] = llm.NewChatAgent(client, agentOpts...)
	}

	stores := make(map[string]port.AttachmentStore, len(cfg.AttachmentStores))
	for _, s := range cfg.AttachmentStores {
		store, err := attachmentStoreFromConfig(s)
		if err != nil {
			return nil, fmt.Errorf("construction de l'emplacement de stockage de pièces jointes %q: %w", s.Name, err)
		}
		stores[s.Name] = store
	}

	for _, b := range cfg.TicketBackends {
		backend, err := ticketBackendFromConfig(b, stores)
		if err != nil {
			return nil, fmt.Errorf("construction du backend de tickets %q: %w", b.Name, err)
		}
		r.TicketBackends[model.TicketBackendID(b.Name)] = backend
		r.TicketPolicies[model.TicketBackendID(b.Name)] = model.TicketPolicy{
			Templates: resolveTemplates(b.TicketTemplates, templates),
			Tags:      b.Tags,
		}
	}

	for _, p := range cfg.Projects {
		project := projectFromConfig(p)
		r.Projects = append(r.Projects, project)
		r.ProjectByID[project.ID] = project
	}

	for _, p := range cfg.Personas {
		r.Personas = append(r.Personas, personaFromConfig(p, templates))
	}

	idpConfigs := make([]auth.IdPConfig, 0, len(cfg.IdPs))
	for _, idp := range cfg.IdPs {
		idpConfigs = append(idpConfigs, auth.IdPConfig{
			Name:         idp.Name,
			Label:        idp.Label,
			Type:         idp.Type,
			Issuer:       idp.Issuer,
			ClientID:     idp.ClientID,
			ClientSecret: idp.ClientSecret,
			RedirectURL:  idp.RedirectURL,
		})
	}
	manager, err := auth.NewManager(ctx, idpConfigs)
	if err != nil {
		return nil, fmt.Errorf("initialisation des fournisseurs OIDC: %w", err)
	}
	r.AuthManager = manager

	return r, nil
}

// ProjectsForEmail retourne les projets auxquels email appartient, avec le
// rôle résolu (SPEC §Authentification, points 2-4).
func (r *Registry) ProjectsForEmail(email string) []ProjectAccess {
	var accesses []ProjectAccess
	for _, p := range r.Projects {
		if role, ok := auth.ResolveRole(p, email); ok {
			accesses = append(accesses, ProjectAccess{Project: p, Role: role})
		}
	}
	return accesses
}

// PersonasForEmail retourne les personas correspondant à email pour le projet
// projectID, dans l'ordre de déclaration (cf. model.Personas.Resolve) — les
// services les résolvent eux-mêmes, cette méthode sert aux handlers qui n'en
// passent par aucun (page d'accueil de projet, cf. handler.ProjectHome).
func (r *Registry) PersonasForEmail(projectID model.ProjectID, email string) model.Personas {
	return r.Personas.Resolve(projectID, func(pattern string) bool {
		return auth.MatchesPattern(email, pattern)
	})
}

// ProjectAccess associe un projet au rôle résolu pour un utilisateur donné.
type ProjectAccess struct {
	Project model.Project
	Role    model.Role
}

// mcpServersFromConfig convertit les serveurs MCP déclarés par un agent ou une
// persona (cf. config.MCPServerConfig) — le transport http est le défaut.
func mcpServersFromConfig(servers []config.MCPServerConfig) []model.MCPServer {
	out := make([]model.MCPServer, 0, len(servers))
	for _, s := range servers {
		transport := model.MCPTransport(s.Type)
		if transport == "" {
			transport = model.MCPTransportHTTP
		}
		out = append(out, model.MCPServer{
			Name:      s.Name,
			Transport: transport,
			URL:       s.URL,
			Headers:   s.Headers,
			Command:   s.Command,
			Args:      s.Args,
			Env:       s.Env,
		})
	}
	return out
}

func agentFromConfig(a config.AgentConfig) model.Agent {
	mcpServers := mcpServersFromConfig(a.MCPServers)
	maxCompletionTokens := a.MaxCompletionTokens
	if maxCompletionTokens == 0 {
		maxCompletionTokens = config.DefaultMaxCompletionTokens
	}
	maxSequentialToolCalls := a.MaxSequentialToolCalls
	if maxSequentialToolCalls == 0 {
		maxSequentialToolCalls = config.DefaultMaxSequentialToolCalls
	}
	toolTimeoutSeconds := a.ToolTimeoutSeconds
	if toolTimeoutSeconds == 0 {
		toolTimeoutSeconds = config.DefaultToolTimeoutSeconds
	}
	// Négatif : désactivation explicite de la borne, transmise telle quelle
	// (l'agent la lit comme « aucune limite »).
	maxToolResultBytes := a.MaxToolResultBytes
	if maxToolResultBytes == 0 {
		maxToolResultBytes = config.DefaultMaxToolResultBytes
	}
	maxToolContextBytes := a.MaxToolContextBytes
	if maxToolContextBytes == 0 {
		maxToolContextBytes = config.DefaultMaxToolContextBytes
	}
	return model.Agent{
		ID:                     model.AgentID(a.Name),
		Provider:               a.Provider,
		Model:                  a.Model,
		BaseURL:                a.BaseURL,
		SystemPrompt:           a.SystemPrompt,
		MCPServers:             mcpServers,
		SummaryModel:           a.SummaryModel,
		MaxCompletionTokens:    maxCompletionTokens,
		MaxSequentialToolCalls: maxSequentialToolCalls,
		ToolTimeout:            time.Duration(toolTimeoutSeconds) * time.Second,
		MaxToolResultBytes:     maxToolResultBytes,
		MaxToolContextBytes:    maxToolContextBytes,
		ReasoningEffort:        a.ReasoningEffort,
		ExtraFields:            a.ExtraFields,
	}
}

func ticketBackendFromConfig(b config.TicketBackendConfig, stores map[string]port.AttachmentStore) (port.TicketBackend, error) {
	switch b.Type {
	case "gitea":
		var store port.AttachmentStore
		if b.Gitea.AttachmentStore != "" {
			store = stores[b.Gitea.AttachmentStore]
		}
		return gitea.New(gitea.Config{
			BaseURL:         b.Gitea.BaseURL,
			Token:           b.Gitea.Token,
			Owner:           b.Gitea.Owner,
			Repo:            b.Gitea.Repo,
			AttachmentStore: store,
		}), nil
	case "github":
		return github.New(github.Config{
			BaseURL:         b.GitHub.BaseURL,
			Token:           b.GitHub.Token,
			Owner:           b.GitHub.Owner,
			Repo:            b.GitHub.Repo,
			AttachmentStore: stores[b.GitHub.AttachmentStore],
		}), nil
	default:
		return nil, fmt.Errorf("type de backend %q non supporté pour l'instant", b.Type)
	}
}

// NewAttachmentStore construit l'emplacement de stockage nommé name parmi ceux
// déclarés dans cfg. Retourne (nil, nil) si name est vide — l'emplacement est
// alors simplement non configuré, ce qui n'est pas une erreur.
//
// Exportée pour les usages qui ont besoin d'un store *avant* Build : le
// stockage des médias de chat combine un store et la base de données, que le
// registre ne connaît pas (cf. WithToolMediaStore).
func NewAttachmentStore(cfg *config.Config, name string) (port.AttachmentStore, error) {
	if name == "" {
		return nil, nil
	}

	for _, s := range cfg.AttachmentStores {
		if s.Name == name {
			return attachmentStoreFromConfig(s)
		}
	}

	// config.Validate refuse déjà une référence inconnue : y arriver signale
	// un appelant qui a court-circuité la validation.
	return nil, fmt.Errorf("emplacement de stockage %q introuvable", name)
}

// attachmentStoreFromConfig construit un port.AttachmentStore depuis sa
// configuration (cf. internal/config.AttachmentStoreConfig) — validé en
// amont par config.Validate (type connu, bloc correspondant présent).
func attachmentStoreFromConfig(s config.AttachmentStoreConfig) (port.AttachmentStore, error) {
	switch s.Type {
	case "local":
		return attachment.NewLocalStore(s.Local.Directory)
	case "s3":
		return attachment.NewS3Store(attachment.S3Config{
			Endpoint:  s.S3.Endpoint,
			Bucket:    s.S3.Bucket,
			Prefix:    s.S3.Prefix,
			Region:    s.S3.Region,
			UseSSL:    s.S3.UseSSL,
			AccessKey: s.S3.AccessKey,
			SecretKey: s.S3.SecretKey,
		})
	default:
		return nil, fmt.Errorf("type d'emplacement de stockage %q non supporté", s.Type)
	}
}

func personaFromConfig(p config.PersonaConfig, templates map[string]model.TicketTemplate) model.Persona {
	projects := make([]model.ProjectID, 0, len(p.Projects))
	for _, slug := range p.Projects {
		projects = append(projects, model.ProjectID(slug))
	}
	return model.Persona{
		Name:            p.Name,
		Prompt:          p.Prompt,
		Filters:         p.Filters,
		Projects:        projects,
		MCPServers:      mcpServersFromConfig(p.MCPServers),
		TicketTemplates: resolveTemplates(p.TicketTemplates, templates),
		Homepage:        p.Homepage,
	}
}

// resolveTemplates matérialise des références par nom (backend ou persona)
// en modèles de tickets — chaque nom est garanti présent par config.Validate.
func resolveTemplates(names []string, templates map[string]model.TicketTemplate) []model.TicketTemplate {
	if len(names) == 0 {
		return nil
	}
	out := make([]model.TicketTemplate, 0, len(names))
	for _, name := range names {
		out = append(out, templates[name])
	}
	return out
}

func projectFromConfig(p config.ProjectConfig) model.Project {
	rules := make([]model.MembershipRule, 0, len(p.Membership))
	for _, m := range p.Membership {
		rules = append(rules, model.MembershipRule{Pattern: m.Pattern, Role: model.Role(m.Role)})
	}
	return model.Project{
		ID:            model.ProjectID(p.Slug),
		Name:          p.Name,
		AgentID:       model.AgentID(p.Agent),
		TicketBackend: model.TicketBackendID(p.TicketBackend),
		Membership:    rules,
		Homepage:      p.Homepage,
	}
}
