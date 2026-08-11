package handler

import (
	"context"
	"testing"
	"time"
)

// TestStreamRegistryStopMarksAndCancels : arrêter une génération doit à la fois
// la marquer comme interrompue à la demande — c'est ce qui distingue un arrêt
// volontaire d'un échec, et donc ce qui décide de conserver la réponse
// partielle — et annuler son contexte.
func TestStreamRegistryStopMarksAndCancels(t *testing.T) {
	var reg streamRegistry
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	stream := reg.begin(7, cancel)
	if stream.stoppedByUser() {
		t.Fatal("une génération qui démarre ne doit pas être marquée interrompue")
	}

	if reg.stop(7) == nil {
		t.Fatal("la génération en cours doit être trouvée")
	}
	if !stream.stoppedByUser() {
		t.Fatal("l'arrêt doit être attribué à l'utilisateur")
	}
	if ctx.Err() == nil {
		t.Fatal("l'arrêt doit annuler le contexte de génération")
	}
}

// TestStreamRegistryStopWithoutGeneration : ne rien trouver à arrêter est un cas
// bénin (le flux vient de se terminer), pas une erreur.
func TestStreamRegistryStopWithoutGeneration(t *testing.T) {
	var reg streamRegistry
	if reg.stop(7) != nil {
		t.Fatal("aucune génération ne doit être trouvée")
	}
}

// TestStreamRegistryWaitUntilEnd : wait ne doit rendre la main qu'une fois la
// génération réellement terminée — c'est cette garantie qui permet de rembobiner
// une conversation sans qu'une réponse s'y écrive après coup.
func TestStreamRegistryWaitUntilEnd(t *testing.T) {
	var reg streamRegistry
	stream := reg.begin(7, func() {})

	released := make(chan struct{})
	go func() {
		stream.wait(context.Background())
		close(released)
	}()

	select {
	case <-released:
		t.Fatal("wait a rendu la main avant la fin de la génération")
	case <-time.After(20 * time.Millisecond):
	}

	reg.end(7, stream)

	select {
	case <-released:
	case <-time.After(time.Second):
		t.Fatal("wait n'a pas été libéré par la fin de la génération")
	}
}

// TestStreamRegistryWaitHonoursContext : l'attente est bornée par le contexte de
// l'appelant — une génération qui ne se terminerait pas ne doit pas retenir la
// requête indéfiniment.
func TestStreamRegistryWaitHonoursContext(t *testing.T) {
	var reg streamRegistry
	stream := reg.begin(7, func() {})

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	done := make(chan struct{})
	go func() {
		stream.wait(ctx)
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("wait doit rendre la main sur annulation du contexte")
	}
}

// TestStreamRegistryLateEndKeepsSuccessor : un flux qui se termine après avoir
// été supplanté ne doit pas désinscrire son successeur, sous peine de rendre
// celui-ci impossible à arrêter.
func TestStreamRegistryLateEndKeepsSuccessor(t *testing.T) {
	var reg streamRegistry

	canceled := false
	first := reg.begin(7, func() { canceled = true })
	second := reg.begin(7, func() {})

	if !canceled {
		t.Fatal("la génération supplantée doit être annulée")
	}

	// Le premier flux se termine tardivement, après son remplacement.
	reg.end(7, first)

	if reg.stop(7) != second {
		t.Fatal("le successeur doit rester arrêtable")
	}
}
