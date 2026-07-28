package i18n

import (
	"context"
	"fmt"
	"strings"

	"golang.org/x/text/language"
	"gopkg.in/yaml.v3"
)

// anyLanguage est la clé sous laquelle est rangé un libellé écrit sous forme
// scalaire. Ce n'est pas un code de langue valide, il ne peut donc pas entrer
// en collision avec une entrée du dictionnaire.
const anyLanguage = "*"

// Localized est un libellé de configuration traduisible (libellé de bouton
// d'IdP, de modèle de ticket, objet de courriel…). Il s'écrit en YAML de deux
// façons :
//
//	label: "GitHub"                    # un seul libellé, servi en toute langue
//
//	label:                             # un libellé par langue
//	  fr: "Se connecter avec GitHub"
//	  en: "Sign in with GitHub"
//	  es: "Iniciar sesión con GitHub"
//
// Une langue non supportée dans le dictionnaire est refusée au chargement de
// la configuration, plutôt que de passer inaperçue jusqu'au premier visiteur
// concerné (cf. SPEC §Edge Cases : fail-fast).
type Localized map[string]string

// Static construit un libellé unique, servi quelle que soit la langue.
// Équivalent de la forme scalaire en YAML.
func Static(label string) Localized {
	if label == "" {
		return nil
	}
	return Localized{anyLanguage: label}
}

// UnmarshalYAML accepte la forme scalaire comme la forme dictionnaire.
func (l *Localized) UnmarshalYAML(node *yaml.Node) error {
	switch node.Kind {
	case yaml.ScalarNode:
		var label string
		if err := node.Decode(&label); err != nil {
			return err
		}
		*l = Static(label)
		return nil

	case yaml.MappingNode:
		var byLang map[string]string
		if err := node.Decode(&byLang); err != nil {
			return err
		}
		out := make(Localized, len(byLang))
		for lang, label := range byLang {
			tag, err := language.Parse(lang)
			if err != nil || !isSupported(tag) {
				return fmt.Errorf("libellé ligne %d: langue %q non supportée (attendu %s)", node.Line, lang, supportedCodes())
			}
			out[tag.String()] = label
		}
		*l = out
		return nil

	default:
		return fmt.Errorf("libellé ligne %d: chaîne ou dictionnaire par langue attendu", node.Line)
	}
}

// Resolve retourne le libellé dans la langue de ctx.
func (l Localized) Resolve(ctx context.Context) string {
	return l.ResolveLang(Lang(ctx))
}

// ResolveLang retourne le libellé dans la langue lang. À défaut : le libellé
// scalaire, puis la première langue supportée renseignée — un libellé
// configuré vaut toujours mieux qu'un vide, y compris dans la mauvaise langue.
func (l Localized) ResolveLang(lang string) string {
	if label := l[lang]; label != "" {
		return label
	}
	if label := l[anyLanguage]; label != "" {
		return label
	}
	for _, tag := range Supported {
		if label := l[tag.String()]; label != "" {
			return label
		}
	}
	return ""
}

// Empty indique qu'aucun libellé n'est renseigné, quelle que soit la langue —
// c'est ce qui déclenche les valeurs de repli des appelants.
func (l Localized) Empty() bool {
	return l.ResolveLang(DefaultLanguage.String()) == ""
}

func isSupported(tag language.Tag) bool {
	base, _ := tag.Base()
	for _, supported := range Supported {
		if supported.String() == base.String() {
			return true
		}
	}
	return false
}

func supportedCodes() string {
	codes := make([]string, 0, len(Supported))
	for _, tag := range Supported {
		codes = append(codes, tag.String())
	}
	return strings.Join(codes, ", ")
}
