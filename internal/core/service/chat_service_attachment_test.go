package service_test

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"edecan/internal/core/model"
	"edecan/internal/core/port"
	"edecan/internal/core/service"
	"edecan/internal/infra/attachment"
	gormrepo "edecan/internal/infra/persistence/gorm"
)

// attachmentFixture monte un ChatService dont les pièces jointes sont activées,
// adossé à une base et à un magasin de fichiers temporaires, et y sème une
// session appartenant à ownerID.
type attachmentFixture struct {
	svc         *service.ChatService
	attachments port.MessageAttachmentRepository
	sessionID   model.SessionID
}

func newAttachmentFixture(t *testing.T, ownerID model.UserID) attachmentFixture {
	t.Helper()

	dir := t.TempDir()
	db, err := gormrepo.Open(filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatalf("ouverture base de test: %v", err)
	}
	store, err := attachment.NewLocalStore(filepath.Join(dir, "store"))
	if err != nil {
		t.Fatalf("ouverture magasin de test: %v", err)
	}

	sessions := gormrepo.NewSessionRepository(db)
	msgs := gormrepo.NewMessageRepository(db)
	flags := gormrepo.NewRelevanceFlagRepository(db)
	attachments := gormrepo.NewMessageAttachmentRepository(db)

	sess := &model.Session{
		ProjectID: "projet-test",
		UserID:    ownerID,
		Status:    model.SessionStatusActive,
		CreatedAt: time.Now(),
		UpdatedAt: time.Now(),
	}
	if err := sessions.Save(context.Background(), sess); err != nil {
		t.Fatalf("création session: %v", err)
	}

	svc := service.NewChatService(sessions, msgs, flags, nil, nil, nil, nil, nil,
		service.WithAttachments(attachments, store),
	)
	return attachmentFixture{svc: svc, attachments: attachments, sessionID: sess.ID}
}

func textFile(name, body string) service.NewAttachment {
	return service.NewAttachment{Filename: name, MimeType: "text/plain", Content: strings.NewReader(body)}
}

// TestPostUserMessageStoresAttachments : les fichiers joints sont rattachés au
// message, avec leur taille effective — c'est elle, et non une valeur annoncée
// par le client, qui borne ensuite ce qui entre dans le contexte du modèle.
func TestPostUserMessageStoresAttachments(t *testing.T) {
	f := newAttachmentFixture(t, 1)
	ctx := context.Background()

	msg, err := f.svc.PostUserMessage(ctx, f.sessionID, 1, "voici le journal", textFile("app.log", "erreur 500"))
	if err != nil {
		t.Fatalf("envoi: %v", err)
	}
	if len(msg.Attachments) != 1 {
		t.Fatalf("attendu 1 pièce jointe, obtenu %d", len(msg.Attachments))
	}

	a := msg.Attachments[0]
	if a.MessageID != msg.ID || a.SessionID != f.sessionID {
		t.Fatalf("pièce jointe mal rattachée: %+v", a)
	}
	if a.Size != int64(len("erreur 500")) {
		t.Fatalf("taille attendue %d, obtenue %d", len("erreur 500"), a.Size)
	}
	if a.Ref == "" {
		t.Fatal("la référence de stockage doit être renseignée")
	}
}

// TestListMessagesHydratesAttachments : relire une conversation doit restituer
// les fichiers joints, sinon ils disparaîtraient de l'affichage au rechargement
// de la page.
func TestListMessagesHydratesAttachments(t *testing.T) {
	f := newAttachmentFixture(t, 1)
	ctx := context.Background()

	if _, err := f.svc.PostUserMessage(ctx, f.sessionID, 1, "sans fichier"); err != nil {
		t.Fatalf("premier envoi: %v", err)
	}
	if _, err := f.svc.PostUserMessage(ctx, f.sessionID, 1, "avec fichier", textFile("trace.txt", "abc")); err != nil {
		t.Fatalf("second envoi: %v", err)
	}

	messages, err := f.svc.ListMessages(ctx, f.sessionID, 1)
	if err != nil {
		t.Fatalf("relecture: %v", err)
	}
	if len(messages) != 2 {
		t.Fatalf("attendu 2 messages, obtenu %d", len(messages))
	}
	if len(messages[0].Attachments) != 0 {
		t.Fatalf("le premier message n'a aucun fichier joint, obtenu %d", len(messages[0].Attachments))
	}
	if len(messages[1].Attachments) != 1 || messages[1].Attachments[0].Filename != "trace.txt" {
		t.Fatalf("pièce jointe non restituée: %+v", messages[1].Attachments)
	}
}

// TestPostUserMessageWithoutStore : sans magasin configuré, joindre un fichier
// est refusé — l'interface ne le propose pas, mais le service reste l'autorité.
func TestPostUserMessageWithoutStore(t *testing.T) {
	svc, sessionID, _ := newChatService(t, 1)
	ctx := context.Background()

	if svc.AttachmentsEnabled() {
		t.Fatal("les pièces jointes ne doivent pas être actives sans magasin")
	}
	_, err := svc.PostUserMessage(ctx, sessionID, 1, "tiens", textFile("a.txt", "x"))
	if !errors.Is(err, service.ErrAttachmentsUnavailable) {
		t.Fatalf("attendu ErrAttachmentsUnavailable, obtenu %v", err)
	}
}

// TestEditUserMessageDropsLaterAttachments : le rembobinage doit emporter les
// pièces jointes des messages supprimés — une pièce jointe orpheline resterait
// atteignable par son URL alors que son message n'existe plus. Celles du
// message édité, elles, survivent : l'utilisateur corrige son texte, il ne
// redépose pas ses fichiers.
func TestEditUserMessageDropsLaterAttachments(t *testing.T) {
	f := newAttachmentFixture(t, 1)
	ctx := context.Background()

	first, err := f.svc.PostUserMessage(ctx, f.sessionID, 1, "première question", textFile("garde.txt", "gardé"))
	if err != nil {
		t.Fatalf("premier envoi: %v", err)
	}
	if err := f.svc.FinalizeReply(ctx, f.sessionID, "une réponse", "", nil); err != nil {
		t.Fatalf("réponse: %v", err)
	}
	if _, err := f.svc.PostUserMessage(ctx, f.sessionID, 1, "seconde question", textFile("perdu.txt", "perdu")); err != nil {
		t.Fatalf("second envoi: %v", err)
	}

	if _, err := f.svc.EditUserMessage(ctx, f.sessionID, 1, first.ID, "première question corrigée"); err != nil {
		t.Fatalf("réédition: %v", err)
	}

	remaining, err := f.attachments.ListBySession(ctx, f.sessionID)
	if err != nil {
		t.Fatalf("relecture des pièces jointes: %v", err)
	}
	if len(remaining) != 1 {
		t.Fatalf("attendu la seule pièce jointe du message conservé, obtenu %d", len(remaining))
	}
	if remaining[0].Filename != "garde.txt" {
		t.Fatalf("mauvaise pièce jointe conservée: %q", remaining[0].Filename)
	}
}

// TestDeleteSessionDropsAttachments : supprimer une session coupe l'accès à ses
// fichiers, comme à ses médias d'outils.
func TestDeleteSessionDropsAttachments(t *testing.T) {
	f := newAttachmentFixture(t, 1)
	ctx := context.Background()

	if _, err := f.svc.PostUserMessage(ctx, f.sessionID, 1, "question", textFile("a.txt", "x")); err != nil {
		t.Fatalf("envoi: %v", err)
	}
	if err := f.svc.DeleteSession(ctx, f.sessionID, 1); err != nil {
		t.Fatalf("suppression: %v", err)
	}

	remaining, err := f.attachments.ListBySession(ctx, f.sessionID)
	if err != nil {
		t.Fatalf("relecture des pièces jointes: %v", err)
	}
	if len(remaining) != 0 {
		t.Fatalf("aucune pièce jointe ne doit subsister, obtenu %d", len(remaining))
	}
}
