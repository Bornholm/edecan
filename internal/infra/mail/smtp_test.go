package mail

import (
	"context"
	"errors"
	"net"
	"os"
	"testing"
	"time"

	"edecan/internal/core/port"
)

// Un serveur qui accepte la connexion puis se tait ne doit pas bloquer l'envoi.
func TestSendGivesUpOnSilentServer(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()

	for _, encryption := range []string{"none", "tls"} {
		m := NewSMTPMailer(Config{Host: "127.0.0.1", Port: listener.Addr().(*net.TCPAddr).Port, From: "edecan@example.test", Encryption: encryption})
		m.timeout = 50 * time.Millisecond
		done := make(chan error, 1)
		go func() {
			done <- m.SendTicketUpdate(context.Background(), port.TicketUpdateMail{To: "camille@example.test", Closed: true})
		}()
		select {
		case err := <-done:
			if !errors.Is(err, os.ErrDeadlineExceeded) {
				t.Errorf("%s : erreur = %v", encryption, err)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("%s : l'envoi ne rend pas la main", encryption)
		}
	}
}
