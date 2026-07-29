package model

import (
	"strings"

	"edecan/internal/i18n"
)

// MembershipRule associe un pattern d'email à un rôle pour un projet
// (SPEC §Authentification, point 2 et 3).
type MembershipRule struct {
	Pattern string
	Role    Role
}

// Project est un espace de support configuré, associé à un agent et des
// règles d'appartenance utilisateur. Le backend de tickets est optionnel :
// laissé vide, le projet ne propose que l'interface de chat (pas de tickets
// ni de handover) — cf. HasTicketBackend.
// Les projets sont définis dans la configuration YAML — ce ne sont pas des
// entités persistées en base (cf. SPEC §Configuration).
type Project struct {
	ID            ProjectID
	Name          string
	AgentID       AgentID
	TicketBackend TicketBackendID
	Membership    []MembershipRule
	// Homepage est le contenu Markdown de la page d'accueil du projet,
	// déclinable par langue. Vide, le projet n'a pas de page d'accueil propre
	// — sauf si une persona correspondante en apporte une
	// (cf. HomepageContent).
	Homepage i18n.Localized
}

// HasTicketBackend indique si le projet est adossé à un backend de tickets.
// Un projet sans backend est « chat-only » : toute l'UI et les routes liées
// aux tickets (liste, détail, handover) sont désactivées pour lui.
func (p Project) HasTicketBackend() bool {
	return p.TicketBackend != ""
}

// HomepageContent compose le contenu Markdown de la page d'accueil du projet
// dans la langue lang : celui du projet, suivi des sections apportées par les
// personas correspondantes (matched est supposé déjà résolu pour
// l'utilisateur et le projet, cf. Personas.Resolve) — même principe d'ajout
// que MergeMCPServers et TicketPolicy.CandidateTemplates, à ceci près qu'un
// contenu ne remplace jamais un autre : ils se suivent.
//
// Un résultat vide signifie que le projet n'a pas de page d'accueil pour cet
// utilisateur : ni entrée « Accueil » dans le rail, ni route servie.
func (p Project) HomepageContent(lang string, matched Personas) string {
	sections := make([]string, 0, 1+len(matched))
	for _, content := range append([]i18n.Localized{p.Homepage}, matched.Homepages()...) {
		if section := strings.TrimSpace(content.ResolveLang(lang)); section != "" {
			sections = append(sections, section)
		}
	}
	return strings.Join(sections, "\n\n")
}

// HasHomepage indique si le projet dispose d'une page d'accueil pour
// l'utilisateur dont les personas correspondantes sont matched. La présence
// d'un contenu ne dépend pas de la langue : i18n.Localized retombe sur la
// première langue renseignée quand la langue demandée manque.
func (p Project) HasHomepage(matched Personas) bool {
	return p.HomepageContent(i18n.DefaultLanguage.String(), matched) != ""
}

// RoleFor résout le rôle d'un email pour ce projet. ok est false si aucune
// règle ne correspond (l'utilisateur n'est pas membre du projet).
func (p Project) RoleFor(matches func(pattern string) bool) (role Role, ok bool) {
	var roles []Role
	for _, rule := range p.Membership {
		if matches(rule.Pattern) {
			roles = append(roles, rule.Role)
		}
	}
	if len(roles) == 0 {
		return "", false
	}
	return HighestRole(roles), true
}
