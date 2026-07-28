package page

import "github.com/a-h/templ"

// confirmScript compose le gestionnaire onsubmit d'un formulaire destructif :
// une confirmation navigateur portant un message traduit. Le message est
// injecté sous forme de littéral JSON — pas d'apostrophe à échapper à la main
// quand la traduction en contient (« Cette action est irréversible. »).
func confirmScript(message string) templ.ComponentScript {
	encoded, err := templ.JSONString(message)
	if err != nil {
		// Un message non sérialisable est inconcevable ici (chaîne UTF-8 issue
		// du catalogue) ; on préfère malgré tout confirmer sans texte plutôt
		// que d'exécuter du JavaScript malformé.
		return templ.JSUnsafeFuncCall("return confirm('')")
	}
	return templ.JSUnsafeFuncCall("return confirm(" + encoded + ")")
}
