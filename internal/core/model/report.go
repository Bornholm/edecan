package model

import "time"

// ConversationReport est le signalement d'un dysfonctionnement par
// l'utilisateur d'une conversation.
//
// Contrairement à un partage, il conserve une copie de la conversation : elle
// doit rester examinable telle qu'elle était, même corrigée ou supprimée depuis.
// Cette copie contient les tours d'outils et n'est donc lisible que par les
// administrateurs désignés ; elle est effacée au bout de la durée de conservation
// configurée.
type ConversationReport struct {
	ID ReportID
	// Token désigne le signalement dans son adresse. Aléatoire, il ne dispense
	// pas de s'authentifier.
	Token     string
	SessionID SessionID
	// Content est la conversation exportée, en JSON.
	Content   []byte
	CreatedAt time.Time
}

// MaxReportCommentLength borne le commentaire d'un signalement, en caractères.
const MaxReportCommentLength = 5000
