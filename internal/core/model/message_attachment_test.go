package model_test

import (
	"testing"

	"edecan/internal/core/model"
)

// TestAttachmentKind : la classification décide de ce que le modèle reçoit —
// une image à regarder, un texte à lire, ou la seule mention du fichier. Elle
// doit tolérer les paramètres de type MIME et la casse, tels que les
// navigateurs les envoient.
func TestAttachmentKind(t *testing.T) {
	cases := []struct {
		mimeType string
		want     model.AttachmentKind
	}{
		{"image/png", model.AttachmentKindImage},
		{"IMAGE/JPEG", model.AttachmentKindImage},
		{"text/plain; charset=utf-8", model.AttachmentKindText},
		{"text/csv", model.AttachmentKindText},
		{"application/json", model.AttachmentKindText},
		{"application/x-yaml", model.AttachmentKindText},
		{"application/pdf", model.AttachmentKindOpaque},
		{"application/zip", model.AttachmentKindOpaque},
		{"", model.AttachmentKindOpaque},
	}

	for _, tc := range cases {
		got := model.MessageAttachment{MimeType: tc.mimeType}.Kind()
		if got != tc.want {
			t.Errorf("Kind(%q) = %v, attendu %v", tc.mimeType, got, tc.want)
		}
	}
}

// TestAttachmentURL : l'adresse d'une pièce jointe ne dépend ni du projet ni de
// la session — c'est ce qui la rend valable dans la conversation privée comme
// dans sa vue publique partagée.
func TestAttachmentURL(t *testing.T) {
	a := model.MessageAttachment{Ref: "abc123"}
	if got := a.URL(); got != "/chat/attachments/abc123" {
		t.Fatalf("URL inattendue: %q", got)
	}
}
