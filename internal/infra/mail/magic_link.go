// Package mail expédie les courriels transactionnels d'edecán via SMTP —
// pour l'instant le seul lien de connexion à usage unique
// (cf. internal/core/port.MagicLinkMailer).
package mail

import (
	"bytes"
	"context"
	"crypto/tls"
	"embed"
	"fmt"
	"html/template"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net"
	"net/mail"
	"net/smtp"
	"net/textproto"
	"strconv"
	texttemplate "text/template"
	"time"

	"edecan/internal/core/port"
)

//go:embed templates/magic_link.html.tmpl templates/magic_link.txt.tmpl
var templates embed.FS

var (
	htmlTemplate = template.Must(template.ParseFS(templates, "templates/magic_link.html.tmpl"))
	textTemplate = texttemplate.Must(texttemplate.ParseFS(templates, "templates/magic_link.txt.tmpl"))
)

// DefaultSubject est l'objet du courriel de connexion quand la configuration
// n'en impose pas d'autre (cf. Config.Subject).
const DefaultSubject = "Votre lien de connexion à edecán"

// expiresAtLayout formate l'échéance du lien pour un lecteur francophone.
const expiresAtLayout = "02/01/2006 à 15:04"

// dialTimeout borne l'établissement de la connexion SMTP — l'envoi se fait en
// arrière-plan de la requête HTTP, il ne doit pas s'éterniser pour autant.
const dialTimeout = 15 * time.Second

// Config décrit le serveur de courriel sortant et l'expéditeur
// (cf. config.MagicLinkConfig / config.SMTPConfig).
type Config struct {
	Host     string
	Port     int
	Username string
	Password string
	// Encryption vaut "starttls" (défaut), "tls" (TLS implicite) ou "none".
	Encryption string
	// InsecureSkipVerify désactive la vérification du certificat du serveur
	// (cf. config.SMTPConfig) — la session reste chiffrée, mais l'identité du
	// serveur n'est plus garantie.
	InsecureSkipVerify bool
	From               string
	FromName           string
	// Subject est l'objet du courriel ; vide, DefaultSubject s'applique.
	Subject string
}

// subject retourne l'objet du courriel, avec son défaut.
func (c Config) subject() string {
	if c.Subject == "" {
		return DefaultSubject
	}
	return c.Subject
}

// tlsConfig est la configuration TLS commune au TLS implicite et à STARTTLS.
func (c Config) tlsConfig() *tls.Config {
	return &tls.Config{
		ServerName:         c.Host,
		InsecureSkipVerify: c.InsecureSkipVerify,
	}
}

// SMTPMailer implémente port.MagicLinkMailer au dessus de net/smtp.
type SMTPMailer struct {
	cfg Config
}

// NewSMTPMailer construit l'expéditeur SMTP. La joignabilité du serveur n'est
// pas vérifiée au démarrage : une panne du relais ne doit pas empêcher edecán
// de servir les connexions par IdP.
func NewSMTPMailer(cfg Config) *SMTPMailer {
	return &SMTPMailer{cfg: cfg}
}

var _ port.MagicLinkMailer = (*SMTPMailer)(nil)

// SendMagicLink compose le message multipart/alternative (texte pur + HTML)
// et l'expédie.
func (m *SMTPMailer) SendMagicLink(ctx context.Context, msg port.MagicLinkMail) error {
	body, err := m.compose(msg)
	if err != nil {
		return err
	}
	return m.send(ctx, msg.To, body)
}

// templateData est le jeu de données exposé aux deux gabarits — l'échéance y
// est déjà formatée, un gabarit n'a pas à connaître de layout Go.
type templateData struct {
	To        string
	URL       string
	ExpiresAt string
}

func (m *SMTPMailer) compose(msg port.MagicLinkMail) ([]byte, error) {
	data := templateData{
		To:        msg.To,
		URL:       msg.URL,
		ExpiresAt: msg.ExpiresAt.Local().Format(expiresAtLayout),
	}

	var text, html bytes.Buffer
	if err := textTemplate.ExecuteTemplate(&text, "magic_link.txt.tmpl", data); err != nil {
		return nil, fmt.Errorf("rendu du gabarit texte du lien de connexion: %w", err)
	}
	if err := htmlTemplate.ExecuteTemplate(&html, "magic_link.html.tmpl", data); err != nil {
		return nil, fmt.Errorf("rendu du gabarit HTML du lien de connexion: %w", err)
	}

	var buf bytes.Buffer
	mp := multipart.NewWriter(&buf)

	from := (&mail.Address{Name: m.cfg.FromName, Address: m.cfg.From}).String()
	headers := []string{
		"From: " + from,
		"To: " + (&mail.Address{Address: msg.To}).String(),
		"Subject: " + mime.QEncoding.Encode("utf-8", m.cfg.subject()),
		"Date: " + time.Now().Format(time.RFC1123Z),
		"MIME-Version: 1.0",
		// multipart/alternative : le client affiche la dernière partie qu'il
		// sait rendre — le HTML s'il en est capable, le texte pur sinon.
		"Content-Type: multipart/alternative; boundary=" + strconv.Quote(mp.Boundary()),
		"",
		"",
	}
	for _, h := range headers {
		buf.WriteString(h)
		buf.WriteString("\r\n")
	}

	// Ordre imposé par la RFC 2046 : de la représentation la plus pauvre à la
	// plus riche.
	if err := writePart(mp, "text/plain; charset=utf-8", text.Bytes()); err != nil {
		return nil, err
	}
	if err := writePart(mp, "text/html; charset=utf-8", html.Bytes()); err != nil {
		return nil, err
	}
	if err := mp.Close(); err != nil {
		return nil, fmt.Errorf("clôture du message: %w", err)
	}
	return buf.Bytes(), nil
}

// writePart ajoute une représentation du message, encodée en
// quoted-printable — indispensable pour que les accents survivent aux relais
// qui n'annoncent pas 8BITMIME.
func writePart(mp *multipart.Writer, contentType string, content []byte) error {
	part, err := mp.CreatePart(textproto.MIMEHeader{
		"Content-Type":              {contentType},
		"Content-Transfer-Encoding": {"quoted-printable"},
	})
	if err != nil {
		return fmt.Errorf("création de la partie %s: %w", contentType, err)
	}
	qp := quotedprintable.NewWriter(part)
	if _, err := qp.Write(content); err != nil {
		return fmt.Errorf("écriture de la partie %s: %w", contentType, err)
	}
	if err := qp.Close(); err != nil {
		return fmt.Errorf("clôture de la partie %s: %w", contentType, err)
	}
	return nil
}

func (m *SMTPMailer) send(ctx context.Context, to string, body []byte) error {
	addr := net.JoinHostPort(m.cfg.Host, strconv.Itoa(m.cfg.Port))

	dialer := &net.Dialer{Timeout: dialTimeout}
	conn, err := dialer.DialContext(ctx, "tcp", addr)
	if err != nil {
		return fmt.Errorf("connexion au serveur SMTP %s: %w", addr, err)
	}

	// TLS implicite : la session est chiffrée avant tout échange SMTP (port
	// 465 historiquement), par opposition à STARTTLS qui négocie en clair.
	if m.cfg.Encryption == "tls" {
		conn = tls.Client(conn, m.cfg.tlsConfig())
	}

	client, err := smtp.NewClient(conn, m.cfg.Host)
	if err != nil {
		conn.Close()
		return fmt.Errorf("dialogue SMTP avec %s: %w", addr, err)
	}
	defer client.Close()

	if m.cfg.Encryption == "" || m.cfg.Encryption == "starttls" {
		if err := client.StartTLS(m.cfg.tlsConfig()); err != nil {
			return fmt.Errorf("négociation STARTTLS avec %s: %w", addr, err)
		}
	}

	if m.cfg.Username != "" {
		auth := smtp.PlainAuth("", m.cfg.Username, m.cfg.Password, m.cfg.Host)
		if err := client.Auth(auth); err != nil {
			return fmt.Errorf("authentification SMTP auprès de %s: %w", addr, err)
		}
	}

	if err := client.Mail(m.cfg.From); err != nil {
		return fmt.Errorf("expéditeur SMTP refusé: %w", err)
	}
	if err := client.Rcpt(to); err != nil {
		return fmt.Errorf("destinataire SMTP refusé: %w", err)
	}

	w, err := client.Data()
	if err != nil {
		return fmt.Errorf("ouverture du corps du message: %w", err)
	}
	if _, err := w.Write(body); err != nil {
		return fmt.Errorf("écriture du corps du message: %w", err)
	}
	if err := w.Close(); err != nil {
		return fmt.Errorf("clôture du corps du message: %w", err)
	}
	return client.Quit()
}
