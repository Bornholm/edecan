package model

import "time"

// MagicLink est un jeton de connexion à usage unique, envoyé par courriel à
// une adresse déjà membre d'au moins un projet (cf. Project.RoleFor). Il
// constitue une voie d'authentification alternative aux IdP OIDC/OAuth2.
//
// Seul le condensat du jeton est conservé (TokenHash) : la valeur en clair
// n'existe que dans le lien envoyé. Une base compromise ne permet donc pas de
// rejouer un lien encore valide.
type MagicLink struct {
	ID        MagicLinkID
	TokenHash string
	Email     string
	ExpiresAt time.Time
	// ConsumedAt, non nul, marque le lien comme déjà utilisé : le rejouer
	// échoue (usage unique).
	ConsumedAt *time.Time
	CreatedAt  time.Time
}

// IsUsable indique si le lien est encore échangeable contre une session à
// l'instant now : ni consommé, ni expiré.
func (l MagicLink) IsUsable(now time.Time) bool {
	return l.ConsumedAt == nil && now.Before(l.ExpiresAt)
}
