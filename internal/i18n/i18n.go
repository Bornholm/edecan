// Package i18n porte les traductions de l'interface d'edecán (français,
// anglais, espagnol). Les catalogues sont embarqués dans le binaire — aucun
// fichier à déployer à côté de l'exécutable, au même titre que les assets
// statiques (cf. internal/http/static).
//
// La langue est négociée par requête (cf. Middleware) et le localisateur
// correspondant voyage dans le contexte : les gabarits templ, qui reçoivent
// déjà un context.Context, appellent T sans qu'aucune propriété de langue
// n'ait à être plombée à travers les vues.
package i18n

import (
	"context"
	"embed"
	"net/http"

	goi18n "github.com/nicksnyder/go-i18n/v2/i18n"
	"golang.org/x/text/language"
)

//go:embed locales/*.json
var locales embed.FS

// DefaultLanguage est la langue de repli : c'est aussi celle dont le
// catalogue fait autorité (les autres en sont la traduction).
var DefaultLanguage = language.French

// Supported énumère les langues proposées, dans l'ordre de préférence.
var Supported = []language.Tag{language.French, language.English, language.Spanish}

// CookieName porte la langue choisie explicitement via ?lang=, pour que le
// choix survive à la navigation.
const CookieName = "edc-lang"

var (
	bundle  *goi18n.Bundle
	matcher = language.NewMatcher(Supported)
)

func init() {
	bundle = goi18n.NewBundle(DefaultLanguage)
	// Le format JSON est déjà déclaré par NewBundle — aucun décodeur
	// supplémentaire à enregistrer.
	for _, tag := range Supported {
		// Un catalogue manquant ou mal formé est une erreur de compilation
		// déguisée (les fichiers sont embarqués) : échouer au démarrage plutôt
		// que de servir une interface à moitié traduite.
		if _, err := bundle.LoadMessageFileFS(locales, "locales/active."+tag.String()+".json"); err != nil {
			panic(err)
		}
	}
}

type ctxKey struct{}

// state est ce qui transite par le contexte : le localisateur pour traduire,
// et la langue retenue pour l'attribut lang du document et pour les traitements
// différés (courriel expédié en arrière-plan, cf. Localizer).
type state struct {
	localizer *goi18n.Localizer
	tag       language.Tag
}

// Middleware négocie la langue de la requête et injecte le localisateur
// correspondant dans le contexte. L'ordre de priorité est : paramètre ?lang=,
// puis cookie edc-lang, puis en-tête Accept-Language, puis DefaultLanguage.
// Un ?lang= reconnu est mémorisé en cookie.
func Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var override, stored string
		if q := r.URL.Query().Get("lang"); q != "" {
			override = q
		}
		if c, err := r.Cookie(CookieName); err == nil {
			stored = c.Value
		}

		tag := match(override, stored, r.Header.Get("Accept-Language"))

		// Le cookie n'est (ré)écrit que sur choix explicite : une simple visite
		// ne fige pas la langue déduite de l'en-tête du navigateur.
		if override != "" && match(override) == tag {
			http.SetCookie(w, &http.Cookie{
				Name:     CookieName,
				Value:    tag.String(),
				Path:     "/",
				HttpOnly: true,
				SameSite: http.SameSiteLaxMode,
				MaxAge:   365 * 24 * 60 * 60,
			})
		}

		next.ServeHTTP(w, r.WithContext(WithLanguage(r.Context(), tag)))
	})
}

// match retourne la langue supportée la plus proche des préférences données
// (chaînes de type « fr », « es-ES » ou en-tête Accept-Language complet).
func match(prefs ...string) language.Tag {
	tag, _, _ := matcher.Match(parse(prefs...)...)
	// Match retourne une variante canonique (ex. « fr-u-rg-frzzzz ») ; seule la
	// base nous intéresse, c'est elle qui nomme les catalogues.
	base, _ := tag.Base()
	return language.MustParse(base.String())
}

func parse(prefs ...string) []language.Tag {
	var tags []language.Tag
	for _, pref := range prefs {
		if pref == "" {
			continue
		}
		parsed, _, err := language.ParseAcceptLanguage(pref)
		if err != nil {
			continue
		}
		tags = append(tags, parsed...)
	}
	return tags
}

// WithLanguage attache à ctx le localisateur de tag. Utile hors requête HTTP
// (tâche de fond, test).
func WithLanguage(ctx context.Context, tag language.Tag) context.Context {
	return context.WithValue(ctx, ctxKey{}, &state{
		localizer: goi18n.NewLocalizer(bundle, tag.String()),
		tag:       tag,
	})
}

// Language retourne la langue retenue pour ctx (DefaultLanguage à défaut).
func Language(ctx context.Context) language.Tag {
	if s, ok := ctx.Value(ctxKey{}).(*state); ok {
		return s.tag
	}
	return DefaultLanguage
}

// Lang retourne le code de langue de ctx (« fr », « en », « es ») — destiné à
// l'attribut lang du document HTML.
func Lang(ctx context.Context) string {
	return Language(ctx).String()
}

// nativeNames nomme chaque langue supportée dans sa propre langue — un
// sélecteur de langue doit rester lisible par qui ne comprend pas celle
// affichée à l'écran.
var nativeNames = map[language.Tag]string{
	language.French:  "Français",
	language.English: "English",
	language.Spanish: "Español",
}

// NativeName retourne le nom de tag dans sa propre langue.
func NativeName(tag language.Tag) string {
	if name, ok := nativeNames[tag]; ok {
		return name
	}
	return tag.String()
}

// Parse convertit un code de langue en une des langues supportées, en
// retombant sur DefaultLanguage. Point d'entrée pour une langue transportée
// hors du contexte (cf. service.MagicLinkService).
func Parse(lang string) language.Tag {
	return match(lang)
}

// T traduit le message id dans la langue de ctx. args est une suite de
// couples clé/valeur alimentant les substitutions du message
// (ex. T(ctx, "chat.session_number", "ID", "42") pour « Session n°{{.ID}} »).
//
// Un identifiant inconnu est retourné tel quel plutôt que de faire échouer le
// rendu : une traduction manquante ne doit jamais produire de page blanche.
func T(ctx context.Context, id string, args ...any) string {
	s, ok := ctx.Value(ctxKey{}).(*state)
	if !ok {
		s = &state{localizer: goi18n.NewLocalizer(bundle, DefaultLanguage.String()), tag: DefaultLanguage}
	}

	cfg := &goi18n.LocalizeConfig{MessageID: id}
	if len(args) > 0 {
		data := make(map[string]any, len(args)/2)
		for i := 0; i+1 < len(args); i += 2 {
			key, ok := args[i].(string)
			if !ok {
				continue
			}
			data[key] = args[i+1]
		}
		cfg.TemplateData = data
	}

	msg, err := s.localizer.Localize(cfg)
	if err != nil {
		return id
	}
	return msg
}
