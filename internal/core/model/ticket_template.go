package model

import "edecan/internal/i18n"

// TicketTemplate est un modèle de rédaction de ticket (rapport de bug,
// demande d'évolution…). Body est un squelette Markdown : lors du handover,
// l'agent choisit parmi les modèles candidats celui qui correspond le mieux à
// la conversation et structure le brouillon selon ce squelette (cf.
// port.ChatAgent.DraftTicket). Label est le libellé présenté aux utilisateurs
// à la place de l'identifiant technique Name — le registre le replie sur Name
// s'il n'est pas configuré, les vues peuvent donc l'utiliser tel quel. Tags
// liste les étiquettes apposées côté backend sur tout ticket créé avec ce
// modèle.
type TicketTemplate struct {
	Name  string
	Label i18n.Localized
	Body  i18n.Localized
	Tags  []string
}

// TicketPolicy regroupe les réglages de création de tickets attachés à un
// backend : ses modèles de tickets (complétés par ceux des personas, cf.
// CandidateTemplates) et les étiquettes apposées sur tout ticket créé via
// edecán, quel que soit le modèle retenu.
type TicketPolicy struct {
	Templates []TicketTemplate
	Tags      []string
}

// CandidateTemplates retourne les modèles de tickets proposés à l'agent lors
// du handover : ceux du backend puis ceux des personas correspondantes
// (matched est supposé déjà résolu pour l'utilisateur et le projet, cf.
// Personas.Resolve), dédupliqués par nom — même principe que MergeMCPServers,
// le backend fait autorité sur un modèle homonyme.
func (p TicketPolicy) CandidateTemplates(matched Personas) []TicketTemplate {
	seen := make(map[string]struct{}, len(p.Templates))
	out := make([]TicketTemplate, 0, len(p.Templates))
	for _, t := range p.Templates {
		seen[t.Name] = struct{}{}
		out = append(out, t)
	}
	for _, persona := range matched {
		for _, t := range persona.TicketTemplates {
			if _, dup := seen[t.Name]; dup {
				continue
			}
			seen[t.Name] = struct{}{}
			out = append(out, t)
		}
	}
	return out
}

// TemplateByName retourne le modèle nommé name parmi templates, ou nil s'il
// n'y figure pas — utilisé pour retrouver le modèle choisi par l'agent (ou
// transmis par le formulaire de handover) parmi les candidats légitimes.
func TemplateByName(templates []TicketTemplate, name string) *TicketTemplate {
	for i := range templates {
		if templates[i].Name == name {
			return &templates[i]
		}
	}
	return nil
}

// TagsFor retourne les étiquettes à apposer sur un ticket créé avec template
// (possiblement nil) : celles du backend puis celles du modèle, dédupliquées
// en préservant l'ordre.
func (p TicketPolicy) TagsFor(template *TicketTemplate) []string {
	var templateTags []string
	if template != nil {
		templateTags = template.Tags
	}

	seen := make(map[string]struct{}, len(p.Tags)+len(templateTags))
	var out []string
	for _, tag := range append(append([]string{}, p.Tags...), templateTags...) {
		if _, dup := seen[tag]; dup {
			continue
		}
		seen[tag] = struct{}{}
		out = append(out, tag)
	}
	return out
}
