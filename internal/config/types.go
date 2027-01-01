// Package config définit le format de configuration YAML d'edecán et son
// chargement (cf. SPEC.md §Configuration).
package config

import "edecan/internal/i18n"

// Role est le rôle attribué à un utilisateur au sein d'un projet.
type Role string

const (
	RoleUser    Role = "user"
	RoleSupport Role = "support"
)

// Config est la racine du fichier de configuration YAML.
type Config struct {
	Server           ServerConfig            `yaml:"server"`
	Branding         BrandingConfig          `yaml:"branding"`
	IdPs             []IdPConfig             `yaml:"idps"`
	MagicLink        MagicLinkConfig         `yaml:"magic_link"`
	Notifications    NotificationsConfig     `yaml:"notifications"`
	Reports          ReportsConfig           `yaml:"reports"`
	Agents           []AgentConfig           `yaml:"agents"`
	AttachmentStores []AttachmentStoreConfig `yaml:"attachment_stores"`
	TicketBackends   []TicketBackendConfig   `yaml:"ticket_backends"`
	TicketTemplates  []TicketTemplateConfig  `yaml:"ticket_templates"`
	Projects         []ProjectConfig         `yaml:"projects"`
	Personas         []PersonaConfig         `yaml:"personas"`
}

// TicketTemplateConfig décrit un modèle de ticket réutilisable (rapport de
// bug, demande d'évolution…), référencé par nom depuis un backend de tickets
// (TicketBackendConfig.TicketTemplates) ou une persona
// (PersonaConfig.TicketTemplates). Body est un squelette Markdown : lors du
// handover, l'agent choisit parmi les modèles proposés celui qui correspond
// le mieux à la conversation et structure le brouillon selon son Body — qui
// se décline par langue, pour que le ticket rédigé soit structuré dans celle
// du demandeur. Label
// est optionnel : c'est le libellé présenté aux utilisateurs (sélecteur de
// modèle de la création directe) à la place de l'identifiant technique Name —
// Name est utilisé s'il est omis. Il se décline par langue
// (cf. i18n.Localized). Tags est optionnel : ces étiquettes sont
// apposées côté backend sur tout ticket créé avec ce modèle, en plus de
// celles du backend (TicketBackendConfig.Tags).
type TicketTemplateConfig struct {
	Name  string         `yaml:"name"`
	Label i18n.Localized `yaml:"label"`
	Body  i18n.Localized `yaml:"body"`
	Tags  []string       `yaml:"tags"`
}

// PersonaConfig décrit une catégorie d'utilisateur connecté, identifiée par une
// série de filtres d'email. Prompt est injecté dans le prompt système de
// l'agent pour donner du contexte sur l'interlocuteur. Projects est optionnel :
// laissé vide, la persona s'applique à tous les projets ; renseigné, il
// restreint sa portée aux projets listés (par slug).
//
// MCPServers est optionnel : les serveurs déclarés s'ajoutent à ceux de
// l'agent pour les sessions des utilisateurs correspondants — de quoi réserver
// des outils à une catégorie d'utilisateurs. Un serveur homonyme d'un serveur
// de l'agent est ignoré (l'agent fait autorité). Au moins l'un de prompt,
// mcp_servers ou homepage doit être renseigné.
//
// Homepage est optionnel : ce contenu Markdown, déclinable par langue
// (cf. i18n.Localized), s'ajoute à la page d'accueil du projet
// (ProjectConfig.Homepage) pour les utilisateurs correspondants — même
// logique d'ajout que prompt et mcp_servers.
//
// TicketTemplates est optionnel : il référence par nom des modèles de tickets
// (ticket_templates) qui s'ajoutent, pour les utilisateurs de cette persona,
// à ceux du backend de tickets du projet (cf.
// TicketBackendConfig.TicketTemplates) — même principe de fusion que pour les
// serveurs MCP : un modèle homonyme d'un modèle du backend est ignoré.
type PersonaConfig struct {
	Name            string            `yaml:"name"`
	Prompt          string            `yaml:"prompt"`
	Filters         []string          `yaml:"filters"`
	Projects        []string          `yaml:"projects"`
	MCPServers      []MCPServerConfig `yaml:"mcp_servers"`
	TicketTemplates []string          `yaml:"ticket_templates"`
	Homepage        i18n.Localized    `yaml:"homepage"`
}

// BrandingConfig personnalise l'enseigne affichée dans l'interface. Title
// remplace « edecán » sur la page de connexion, dans le rail et dans le titre
// des pages (défaut : layout.DefaultBrandTitle). L'attribution « Propulsé par
// edecán », avec la version et le lien vers le dépôt, reste affichée en pied
// de la page de connexion.
//
// Theme est le chemin d'un répertoire contenant un thème : couleurs, polices et
// logo propres à l'exploitant, hors du code d'edecán (cf. docs/themes.md).
type BrandingConfig struct {
	Title string `yaml:"title"`
	Theme string `yaml:"theme"`
}

// ServerConfig regroupe les paramètres d'écoute HTTP et de session.
type ServerConfig struct {
	Addr          string `yaml:"addr"`
	BaseURL       string `yaml:"base_url"`
	SessionSecret string `yaml:"session_secret"`
	SQLitePath    string `yaml:"sqlite_path"`
	// GenerationTimeoutSeconds borne la durée totale de génération d'une réponse
	// de l'agent (streaming SSE) — au delà, un encart d'erreur remplace la bulle
	// plutôt que de laisser l'interface pendre. 0 ⇒ DefaultGenerationTimeoutSeconds.
	GenerationTimeoutSeconds int `yaml:"generation_timeout_seconds"`
	// SSEHeartbeatSeconds est l'intervalle entre deux trames keep-alive SSE,
	// émises pendant les temps morts (appel d'outil long) pour qu'aucun proxy ne
	// coupe une connexion inactive. 0 ⇒ DefaultSSEHeartbeatSeconds.
	SSEHeartbeatSeconds int `yaml:"sse_heartbeat_seconds"`
	// ChatMediaStore nomme l'emplacement de stockage (attachment_stores) des
	// contenus binaires d'une conversation : les images renvoyées par les
	// outils MCP, pour que l'agent puisse les afficher dans ses réponses, et
	// les fichiers joints par les utilisateurs à leurs messages. Laissé vide,
	// l'agent ne conserve aucun média — il ne peut alors que décrire une image,
	// jamais la montrer — et le composer n'offre pas de sélection de fichiers.
	ChatMediaStore string `yaml:"chat_media_store"`
}

// IdPConfig décrit un fournisseur d'identité. Type vaut "oidc" (par défaut)
// ou "oauth2" — pour un fournisseur sans OIDC (pas de découverte, pas
// d'id_token), dont l'échange est traité à part (cf.
// internal/auth/github.go ; seul GitHub est implémenté pour l'instant
// derrière ce type). Issuer est ignoré pour Type "oauth2".
type IdPConfig struct {
	Name string `yaml:"name"`
	// Label est le libellé affiché sur le bouton de la page de connexion
	// (ex. "GitHub", "SSO interne"), déclinable par langue
	// (cf. i18n.Localized). Si vide, Name est utilisé.
	Label        i18n.Localized `yaml:"label"`
	Type         string         `yaml:"type"` // oidc (défaut) | oauth2
	Issuer       string         `yaml:"issuer"`
	ClientID     string         `yaml:"client_id"`
	ClientSecret string         `yaml:"client_secret"`
	RedirectURL  string         `yaml:"redirect_url"`
}

// MagicLinkConfig active et paramètre l'authentification par lien à usage
// unique envoyé par courriel, en supplément optionnel des IdP OIDC/OAuth2.
// Le lien n'est envoyé que si l'adresse saisie correspond aux règles
// d'appartenance d'au moins un projet (cf. ProjectConfig.Membership) — aucune
// inscription n'est possible par ce biais.
//
// Label est le libellé du bouton d'envoi sur la page de connexion, déclinable
// par langue (cf. i18n.Localized) ; omis, le libellé traduit fourni par
// edecán s'applique. TTLSeconds est la durée de validité du lien (défaut
// DefaultMagicLinkTTLSeconds).
type MagicLinkConfig struct {
	Enabled    bool           `yaml:"enabled"`
	Label      i18n.Localized `yaml:"label"`
	TTLSeconds int            `yaml:"ttl_seconds"`
	// From est l'adresse d'expédition, FromName le nom affiché (optionnel,
	// déclinable par langue).
	From     string         `yaml:"from"`
	FromName i18n.Localized `yaml:"from_name"`
	// Subject est l'objet du courriel, déclinable par langue (optionnel :
	// omis, l'objet traduit fourni par edecán s'applique).
	Subject i18n.Localized `yaml:"subject"`
	SMTP    SMTPConfig     `yaml:"smtp"`
}

// NotificationsConfig active l'envoi d'un courriel au demandeur d'un ticket
// quand le support lui répond ou clôt le ticket. From, FromName et SMTP
// reprennent chacun les réglages de magic_link s'ils sont omis
// (cf. Config.NotificationSender) : l'instance n'a le plus souvent qu'un
// serveur de courriel.
//
// PollIntervalSeconds est le délai entre deux relevés des tickets auprès de leur
// backend (défaut DefaultPollIntervalSeconds), donc le retard maximal d'un
// courriel.
type NotificationsConfig struct {
	Enabled             bool           `yaml:"enabled"`
	PollIntervalSeconds int            `yaml:"poll_interval_seconds"`
	From                string         `yaml:"from"`
	FromName            i18n.Localized `yaml:"from_name"`
	SMTP                SMTPConfig     `yaml:"smtp"`
}

// DefaultPollIntervalSeconds est le délai appliqué quand
// NotificationsConfig.PollIntervalSeconds n'est pas renseigné.
const DefaultPollIntervalSeconds = 120

// NotificationSender retourne la configuration des notifications complétée de
// celle des liens de connexion.
func (c *Config) NotificationSender() NotificationsConfig {
	n := c.Notifications
	if n.From == "" {
		n.From = c.MagicLink.From
	}
	if n.FromName.Empty() {
		n.FromName = c.MagicLink.FromName
	}
	if n.SMTP.Host == "" {
		n.SMTP = c.MagicLink.SMTP
	}
	if n.PollIntervalSeconds == 0 {
		n.PollIntervalSeconds = DefaultPollIntervalSeconds
	}
	return n
}

// ReportsConfig active le signalement d'une conversation par son utilisateur : un
// courriel prévient chaque adresse de Recipients, avec un lien pour télécharger
// la conversation. From, FromName et SMTP reprennent les réglages de
// notifications, puis de magic_link, s'ils sont omis (cf. Config.ReportSender).
//
// Le téléchargement exige d'être connecté avec une adresse de Recipients, ou qui
// correspond à un motif de Readers — utile quand Recipients désigne une liste de
// diffusion, avec laquelle personne ne se connecte.
//
// RetentionDays est la durée de conservation des conversations signalées (défaut
// DefaultReportRetentionDays).
type ReportsConfig struct {
	Enabled       bool           `yaml:"enabled"`
	Recipients    []string       `yaml:"recipients"`
	Readers       []string       `yaml:"readers"`
	RetentionDays int            `yaml:"retention_days"`
	From          string         `yaml:"from"`
	FromName      i18n.Localized `yaml:"from_name"`
	SMTP          SMTPConfig     `yaml:"smtp"`
}

// DefaultReportRetentionDays est la durée appliquée quand
// ReportsConfig.RetentionDays n'est pas renseigné.
const DefaultReportRetentionDays = 90

// ReportSender retourne la configuration des signalements, complétée de celle des
// notifications et des liens de connexion.
func (c *Config) ReportSender() ReportsConfig {
	r, n := c.Reports, c.NotificationSender()
	if r.From == "" {
		r.From = n.From
	}
	if r.FromName.Empty() {
		r.FromName = n.FromName
	}
	if r.SMTP.Host == "" {
		r.SMTP = n.SMTP
	}
	if r.RetentionDays == 0 {
		r.RetentionDays = DefaultReportRetentionDays
	}
	return r
}

// SMTPConfig décrit le serveur de courriel sortant. Username/Password
// DOIVENT être injectés via variable d'environnement, jamais en clair dans le
// YAML versionné (cf. SPEC §Sécurité) ; laissés vides, aucune authentification
// n'est tentée. Encryption vaut "starttls" (défaut, port 587), "tls"
// (TLS implicite, port 465) ou "none" (relais local en clair).
//
// InsecureSkipVerify désactive la vérification du certificat présenté par le
// serveur (certificat auto-signé, autorité interne, nom d'hôte discordant).
// La session reste chiffrée, mais plus rien ne garantit l'identité du
// serveur : le courriel — donc le lien de connexion qu'il porte — devient
// interceptable par un intermédiaire. À réserver à un relais de confiance sur
// un réseau maîtrisé ; la bonne réponse en production est d'installer
// l'autorité interne dans le magasin de certificats du système.
type SMTPConfig struct {
	Host               string `yaml:"host"`
	Port               int    `yaml:"port"`
	Username           string `yaml:"username"`
	Password           string `yaml:"password"`
	Encryption         string `yaml:"encryption"`
	InsecureSkipVerify bool   `yaml:"insecure_skip_verify"`
}

// DefaultMagicLinkTTLSeconds est la durée de validité appliquée quand
// MagicLinkConfig.TTLSeconds n'est pas renseignée — assez court pour qu'un
// lien intercepté dans une boîte mail ne reste pas exploitable longtemps.
const DefaultMagicLinkTTLSeconds = 900

// MCPServerConfig référence un serveur d'outils MCP accessible à l'agent.
// Transport sélectionné par Type :
//   - "http" (défaut) : serveur distant en Streamable HTTP — URL et Headers
//     s'appliquent.
//   - "stdio" : serveur local lancé comme sous-processus, communiquant sur
//     stdin/stdout — Command, Args et Env s'appliquent.
type MCPServerConfig struct {
	Name string `yaml:"name"`
	Type string `yaml:"type"` // http (défaut) | stdio
	// URL et Headers : transport http uniquement. Chaque valeur de Headers est
	// un template Go rendu à chaque requête (cf. internal/infra/llm/mcp.go).
	URL     string            `yaml:"url"`
	Headers map[string]string `yaml:"headers"`
	// Command, Args et Env : transport stdio uniquement. Command est
	// l'exécutable du serveur MCP, Args ses arguments, Env les variables
	// d'environnement supplémentaires passées au sous-processus en plus de
	// l'environnement du serveur edecán.
	Command string            `yaml:"command"`
	Args    []string          `yaml:"args"`
	Env     map[string]string `yaml:"env"`
}

// AgentConfig décrit une configuration LLM (system prompt + MCP + modèle).
type AgentConfig struct {
	Name     string `yaml:"name"`
	Provider string `yaml:"provider"`
	Model    string `yaml:"model"`
	// BaseURL permet de pointer vers un endpoint compatible (ex: gateway LLM
	// interne, proxy, déploiement auto-hébergé) plutôt que l'API publique par
	// défaut du provider. Optionnel : le provider applique son URL par défaut
	// si vide.
	BaseURL string `yaml:"base_url"`
	// APIKey DOIT être injectée via variable d'environnement, jamais en clair
	// dans le YAML versionné (cf. SPEC §Sécurité).
	APIKey       string            `yaml:"api_key"`
	SystemPrompt string            `yaml:"system_prompt"`
	MCPServers   []MCPServerConfig `yaml:"mcp_servers"`
	// SummaryModel est le modèle utilisé pour résumer le contexte lorsque la
	// fenêtre du modèle principal est presque atteinte (cf. SPEC §Chat, point 11).
	// Si vide, le modèle principal est réutilisé.
	SummaryModel string `yaml:"summary_model"`
	// MaxCompletionTokens borne la longueur de chaque réponse générée par
	// l'agent — un agent de chat ne doit pas produire de pavés de texte.
	// 0 (défaut) ⇒ DefaultMaxCompletionTokens est appliqué.
	MaxCompletionTokens int `yaml:"max_completion_tokens"`
	// MaxSequentialToolCalls borne le nombre d'allers-retours outil↔LLM
	// enchaînés avant que l'agent ne doive produire une réponse à
	// l'utilisateur — garde-fou contre un agent qui multiplie les appels
	// d'outils sans converger. Une fois le plafond atteint, une dernière
	// réponse est forcée à partir du contexte déjà collecté (cf.
	// internal/infra/llm/agent.go). 0 (défaut) ⇒ DefaultMaxSequentialToolCalls.
	MaxSequentialToolCalls int `yaml:"max_sequential_tool_calls"`
	// ToolTimeoutSeconds borne la durée d'un appel d'outil MCP isolé — au delà,
	// l'appel est abandonné et signalé comme échoué, l'agent poursuivant avec
	// une réponse dégradée. 0 (défaut) ⇒ DefaultToolTimeoutSeconds.
	ToolTimeoutSeconds int `yaml:"tool_timeout_seconds"`
	// MaxToolResultBytes borne le texte qu'un seul appel d'outil peut injecter
	// dans le contexte du modèle — garde-fou contre un serveur MCP verbeux (une
	// recherche qui rend des fichiers entiers) dont les résultats accumulés
	// évincent la réponse elle-même du budget de complétion. Au delà, le
	// résultat est coupé et sa troncature signalée au modèle, qui peut alors
	// affiner sa requête. 0 (défaut) ⇒ DefaultMaxToolResultBytes ; négatif ⇒
	// aucune borne.
	MaxToolResultBytes int `yaml:"max_tool_result_bytes"`
	// MaxToolContextBytes borne le cumul des résultats d'outils d'une même
	// génération. MaxToolResultBytes ne borne qu'un appel isolé : rien n'empêche
	// une dizaine d'appels sous la borne de saturer à eux tous la fenêtre du
	// modèle, qui rend alors une réponse vide — ou que le fournisseur rejette la
	// requête. Une fois ce budget épuisé, la boucle d'outils est close et l'agent
	// conclut avec ce qu'il a collecté. 0 (défaut) ⇒ DefaultMaxToolContextBytes ;
	// négatif ⇒ aucune borne.
	MaxToolContextBytes int `yaml:"max_tool_context_bytes"`
	// ReasoningEffort demande au modèle d'exposer son raisonnement au niveau
	// d'effort indiqué : minimal | low | medium | high | xhigh. Vide (défaut) ⇒
	// non demandé (un raisonnement spontané reste néanmoins affiché). Sans effet
	// sur un modèle qui ne supporte pas le raisonnement.
	ReasoningEffort string `yaml:"reasoning_effort"`
	// ExtraFields injecte des champs supplémentaires, tels quels, dans le corps
	// JSON de chaque requête de complétion — la porte de sortie pour les
	// paramètres propres à un fournisseur qu'edecán ne modélise pas (ex. le
	// bloc `plugins` de l'auto-router d'OpenRouter, qui porte `cost_tier`).
	// Leur contenu n'est ni validé ni interprété : un champ inconnu du
	// fournisseur est rejeté par lui, pas ici.
	//
	// Seuls les providers « openai » et « mistral » transmettent ces champs
	// (cf. genai llm.WithExtraFields) ; Validate refuse la combinaison avec un
	// autre provider plutôt que de les laisser disparaître silencieusement.
	// Pour OpenRouter, passer par provider « openai » + base_url
	// https://openrouter.ai/api/v1, son API étant compatible.
	ExtraFields map[string]any `yaml:"extra_fields"`
}

// providersWithExtraFields énumère les providers dont l'adaptateur genai
// recopie AgentConfig.ExtraFields dans le corps de la requête. Les autres les
// ignorent : les accepter en configuration ferait croire à un réglage actif.
var providersWithExtraFields = []string{"openai", "mistral"}

// DefaultMaxCompletionTokens est la borne appliquée quand AgentConfig.MaxCompletionTokens
// n'est pas renseignée dans le YAML.
const DefaultMaxCompletionTokens = 1024

// DefaultMaxSequentialToolCalls est la borne appliquée quand
// AgentConfig.MaxSequentialToolCalls n'est pas renseignée dans le YAML.
const DefaultMaxSequentialToolCalls = 3

// DefaultMaxToolResultBytes est la borne appliquée quand
// AgentConfig.MaxToolResultBytes n'est pas renseignée dans le YAML. 16 Ko
// laissent passer un résultat de recherche substantiel (quelques extraits de
// code avec leur contexte) sans qu'une poignée d'appels ne suffise à saturer
// la fenêtre du modèle.
const DefaultMaxToolResultBytes = 16 * 1024

// DefaultMaxToolContextBytes est le budget cumulé appliqué quand
// AgentConfig.MaxToolContextBytes n'est pas renseignée dans le YAML. 64 Ko
// représentent de l'ordre de 20 000 à 25 000 tokens de contexte d'outils — de
// quoi étayer une réponse en laissant de la place au reste de la conversation,
// bien en deçà de la fenêtre des modèles courants.
const DefaultMaxToolContextBytes = 64 * 1024

// Valeurs par défaut des réglages de résilience du streaming, appliquées
// quand le YAML ne les renseigne pas (fail-safe : ne casse aucune config
// existante).
const (
	// DefaultToolTimeoutSeconds borne un appel d'outil MCP isolé.
	DefaultToolTimeoutSeconds = 60
	// DefaultGenerationTimeoutSeconds borne la génération complète d'une réponse.
	DefaultGenerationTimeoutSeconds = 120
	// DefaultSSEHeartbeatSeconds est l'intervalle des trames keep-alive SSE.
	DefaultSSEHeartbeatSeconds = 15
)

// TicketBackendConfig décrit un backend de tickets externe.
//
// TicketTemplates (optionnel) référence par nom les modèles de tickets
// (ticket_templates) proposés pour les tickets créés via ce backend — lors du
// handover, l'agent choisit parmi eux (et ceux des personas correspondantes,
// cf. PersonaConfig.TicketTemplates) le plus adapté à la conversation. Tags
// (optionnel) liste les étiquettes apposées côté backend sur TOUT ticket créé
// via edecán, quel que soit le modèle retenu (ex. « via-edecan »).
type TicketBackendConfig struct {
	Name            string               `yaml:"name"`
	Type            string               `yaml:"type"` // gitea | github
	TicketTemplates []string             `yaml:"ticket_templates"`
	Tags            []string             `yaml:"tags"`
	Gitea           *GiteaBackendConfig  `yaml:"gitea"`
	GitHub          *GitHubBackendConfig `yaml:"github"`
}

// GiteaBackendConfig contient les paramètres spécifiques à l'adapter Gitea.
// AttachmentStore est optionnel : laissé vide, les pièces jointes utilisent
// le stockage natif de Gitea (comportement historique) ; renseigné, elles
// sont déposées sur le store désigné (cf. attachment_stores) à la place —
// utile pour ne pas faire transiter ce contenu par Gitea (confidentialité).
type GiteaBackendConfig struct {
	BaseURL         string `yaml:"base_url"`
	Token           string `yaml:"token"`
	Owner           string `yaml:"owner"`
	Repo            string `yaml:"repo"`
	AttachmentStore string `yaml:"attachment_store"`
}

// GitHubBackendConfig contient les paramètres spécifiques à l'adapter
// GitHub. BaseURL est optionnel ("https://api.github.com" par défaut, ou
// "https://<host>/api/v3" pour GitHub Enterprise). AttachmentStore est
// obligatoire : GitHub n'offre aucun stockage natif de pièce jointe rattachée
// à une issue/un commentaire (cf. internal/infra/ticket/github, package doc).
type GitHubBackendConfig struct {
	BaseURL         string `yaml:"base_url"`
	Token           string `yaml:"token"`
	Owner           string `yaml:"owner"`
	Repo            string `yaml:"repo"`
	AttachmentStore string `yaml:"attachment_store"`
}

// AttachmentStoreConfig décrit un emplacement de stockage du contenu des
// pièces jointes, externe au backend de tickets (cf.
// internal/core/port.AttachmentStore) — référencé par nom depuis
// GitHubBackendConfig.AttachmentStore / GiteaBackendConfig.AttachmentStore.
type AttachmentStoreConfig struct {
	Name  string                      `yaml:"name"`
	Type  string                      `yaml:"type"` // local | s3
	Local *LocalAttachmentStoreConfig `yaml:"local"`
	S3    *S3AttachmentStoreConfig    `yaml:"s3"`
}

// LocalAttachmentStoreConfig stocke les pièces jointes sur le disque local
// du serveur edecán, sous Directory.
type LocalAttachmentStoreConfig struct {
	Directory string `yaml:"directory"`
}

// S3AttachmentStoreConfig stocke les pièces jointes sur un stockage objet
// compatible S3 (AWS S3, MinIO, ou toute autre implémentation compatible).
// AccessKey/SecretKey DOIVENT être injectées via variable d'environnement,
// jamais en clair dans le YAML versionné (cf. SPEC §Sécurité).
type S3AttachmentStoreConfig struct {
	Endpoint  string `yaml:"endpoint"`
	Bucket    string `yaml:"bucket"`
	Prefix    string `yaml:"prefix"`
	Region    string `yaml:"region"`
	UseSSL    bool   `yaml:"use_ssl"`
	AccessKey string `yaml:"access_key"`
	SecretKey string `yaml:"secret_key"`
}

// MembershipRule associe un pattern d'email à un rôle pour un projet.
// En cas de correspondances multiples, le rôle le plus élevé gagne
// (Support > User — cf. SPEC §Authentification, point 3).
type MembershipRule struct {
	Pattern string `yaml:"pattern"`
	Role    Role   `yaml:"role"`
}

// ProjectConfig décrit un espace de support : agent, backend de tickets et
// règles d'appartenance utilisateur. TicketBackend est optionnel : laissé
// vide, le projet ne propose que l'interface de chat (pas de tickets ni de
// handover) — cf. model.Project.HasTicketBackend.
//
// Homepage est optionnelle : ce contenu Markdown, déclinable par langue
// (cf. i18n.Localized), est affiché sur une page d'accueil propre au projet,
// servie par défaut à la connexion et au changement de projet. Laissée vide,
// le projet s'ouvre directement sur ses sessions de chat (aucune entrée
// « Accueil » dans le rail). Les personas peuvent y ajouter leurs propres
// sections (cf. PersonaConfig.Homepage).
type ProjectConfig struct {
	Slug          string           `yaml:"slug"`
	Name          string           `yaml:"name"`
	Agent         string           `yaml:"agent"`
	TicketBackend string           `yaml:"ticket_backend"`
	Membership    []MembershipRule `yaml:"membership"`
	Homepage      i18n.Localized   `yaml:"homepage"`
}
