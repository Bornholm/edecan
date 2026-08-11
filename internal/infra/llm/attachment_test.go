package llm

import (
	"context"
	"strings"
	"testing"

	"github.com/bornholm/genai/llm"

	"edecan/internal/core/model"
	"edecan/internal/i18n"
)

// userMessageWith construit un historique d'un seul message utilisateur portant
// les pièces jointes données, et retourne le message tel qu'il sera envoyé au
// modèle.
func userMessageWith(t *testing.T, content string, atts ...model.MessageAttachment) llm.Message {
	t.Helper()
	history := []model.Message{{Role: model.MessageRoleUser, Content: content, Attachments: atts}}
	messages := toLLMMessages(context.Background(), "", false, history)
	// toLLMMessages préfixe la directive de langue : le message de
	// l'utilisateur est le dernier.
	if len(messages) == 0 {
		t.Fatal("aucun message produit")
	}
	return messages[len(messages)-1]
}

// TestImageAttachmentIsSentToModel : une image dont le contenu a été chargé est
// transmise comme pièce jointe multimodale — c'est ce qui permet au modèle de
// la regarder plutôt que d'en parler.
func TestImageAttachmentIsSentToModel(t *testing.T) {
	msg := userMessageWith(t, "voici la capture", model.MessageAttachment{
		Filename: "capture.png",
		MimeType: "image/png",
		Size:     4,
		Data:     []byte("\x89PNG"),
	})

	atts := msg.Attachments()
	if len(atts) != 1 {
		t.Fatalf("attendu 1 pièce jointe transmise, obtenu %d", len(atts))
	}
	if atts[0].Type() != llm.AttachmentTypeImage {
		t.Fatalf("type attendu image, obtenu %v", atts[0].Type())
	}
	// Le nom reste mentionné dans le texte : sans lui, le modèle ne peut pas
	// désigner l'image dans sa réponse lorsqu'il y en a plusieurs.
	if !strings.Contains(msg.Content(), "capture.png") {
		t.Fatalf("le nom de l'image doit être mentionné, obtenu %q", msg.Content())
	}

	// Le texte ne doit surtout pas porter la mention réservée aux fichiers non
	// transmis : le modèle croit ce qu'on lui écrit plutôt que ce qu'on lui
	// montre, et répondrait qu'il ne peut pas voir l'image qu'il vient de
	// recevoir. C'est exactement ce qui s'est produit en usage réel.
	notSent := i18n.T(context.Background(), "prompt.attachment_mention",
		"Name", "capture.png", "Type", "image/png", "Size", model.HumanSize(4))
	if strings.Contains(msg.Content(), notSent) {
		t.Fatalf("une image transmise ne doit pas être annoncée comme non transmise, obtenu %q", msg.Content())
	}
}

// TestTextAttachmentIsInlined : un fichier texte entre dans le corps du message
// — c'est le cas d'usage courant du support (journal, trace, configuration).
func TestTextAttachmentIsInlined(t *testing.T) {
	msg := userMessageWith(t, "regarde ce journal", model.MessageAttachment{
		Filename: "app.log",
		MimeType: "text/plain; charset=utf-8",
		Size:     11,
		Data:     []byte("erreur 500"),
	})

	if len(msg.Attachments()) != 0 {
		t.Fatalf("un fichier texte est inséré dans le contenu, pas transmis en pièce jointe")
	}
	if !strings.Contains(msg.Content(), "erreur 500") {
		t.Fatalf("le contenu du fichier doit être inséré, obtenu %q", msg.Content())
	}
	if !strings.Contains(msg.Content(), "app.log") {
		t.Fatalf("le nom du fichier doit être indiqué, obtenu %q", msg.Content())
	}
}

// TestOpaqueAttachmentIsOnlyMentioned : un format que le modèle ne sait pas
// exploiter n'est que signalé. Il doit savoir que le fichier existe — sinon il
// redemande une information déjà fournie — sans être invité à en inventer le
// contenu.
func TestOpaqueAttachmentIsOnlyMentioned(t *testing.T) {
	msg := userMessageWith(t, "ci-joint l'export", model.MessageAttachment{
		Filename: "export.zip",
		MimeType: "application/zip",
		Size:     2048,
	})

	if len(msg.Attachments()) != 0 {
		t.Fatalf("aucune pièce jointe ne doit être transmise pour un format opaque")
	}
	content := msg.Content()
	if !strings.Contains(content, "export.zip") || !strings.Contains(content, "2.0 ko") {
		t.Fatalf("le fichier doit être décrit (nom et taille), obtenu %q", content)
	}
	if !strings.Contains(content, "ci-joint l'export") {
		t.Fatalf("le texte de l'utilisateur doit être préservé, obtenu %q", content)
	}
}

// TestUnloadedAttachmentFallsBackToMention : une pièce jointe dont le contenu
// n'a pas été chargé (trop volumineuse, lecture en échec) retombe sur la
// mention plutôt que d'être transmise vide ou passée sous silence.
func TestUnloadedAttachmentFallsBackToMention(t *testing.T) {
	msg := userMessageWith(t, "trop gros", model.MessageAttachment{
		Filename: "enorme.png",
		MimeType: "image/png",
		Size:     50 << 20,
	})

	if len(msg.Attachments()) != 0 {
		t.Fatalf("aucune pièce jointe ne doit être transmise sans contenu chargé")
	}
	if !strings.Contains(msg.Content(), "enorme.png") {
		t.Fatalf("le fichier doit rester mentionné, obtenu %q", msg.Content())
	}
}

// TestMessageWithoutAttachmentsIsUnchanged : le chemin ordinaire ne doit rien
// gagner ni perdre — un message sans fichier reste un message simple.
func TestMessageWithoutAttachmentsIsUnchanged(t *testing.T) {
	msg := userMessageWith(t, "une question")
	if msg.Content() != "une question" {
		t.Fatalf("contenu altéré: %q", msg.Content())
	}
	if len(msg.Attachments()) != 0 {
		t.Fatalf("aucune pièce jointe attendue")
	}
}
