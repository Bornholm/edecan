package layout

// DefaultBrandTitle est l'enseigne par défaut, telle qu'affichée avant toute
// personnalisation.
const DefaultBrandTitle = "edecán"

// UpstreamURL est le dépôt du projet, cible du lien d'attribution affiché en
// pied de la page de connexion.
const UpstreamURL = "https://github.com/Bornholm/edecan"

// BrandTitle est le nom d'enseigne affiché dans l'interface (marque du rail,
// carte de connexion, suffixe du titre des pages). Il provient de
// `branding.title` et est fixé une seule fois au démarrage
// (cf. cmd/edecan/main.go) : une variable de paquet évite d'avoir à plomber
// une valeur de configuration immuable à travers toutes les vues.
var BrandTitle = DefaultBrandTitle

// SetBrandTitle applique l'enseigne configurée. Un titre vide laisse le défaut
// en place.
func SetBrandTitle(title string) {
	if title != "" {
		BrandTitle = title
	}
}
