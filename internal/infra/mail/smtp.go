// Package mail expédie les courriels transactionnels d'edecán via SMTP : lien
// de connexion à usage unique et suivi des tickets
// (cf. internal/core/port.MagicLinkMailer et TicketUpdateMailer).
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

	"edecan/internal/i18n"
)

//go:embed templates/*.tmpl
var templates embed.FS

// Les gabarits reçoivent une fonction T liée à la langue du destinataire :
// une seule mise en page pour les trois langues, plutôt qu'un jeu de fichiers
// par langue à maintenir en parallèle. Les gabarits de référence sont analysés
// une fois puis clonés par message — Funcs muterait un gabarit partagé, et
// deux courriels peuvent partir en même temps dans des langues différentes.
var (
	htmlTemplates = template.Must(template.New("").
			Funcs(template.FuncMap{"T": placeholderT}).
			ParseFS(templates, "templates/*.html.tmpl"))
	textTemplates = texttemplate.Must(texttemplate.New("").
			Funcs(texttemplate.FuncMap{"T": placeholderT}).
			ParseFS(templates, "templates/*.txt.tmpl"))
)

// placeholderT n'est là que pour permettre l'analyse des gabarits au
// chargement : la vraie fonction, liée à une langue, est fournie à l'exécution
// (cf. render).
func placeholderT(string, ...any) string { return "" }

// dialTimeout borne l'établissement de la connexion SMTP — l'envoi se fait en
// arrière-plan de la requête HTTP, il ne doit pas s'éterniser pour autant.
const dialTimeout = 15 * time.Second

// sessionTimeout borne ensuite tout l'échange : un serveur qui accepte la
// connexion puis se tait bloquerait sinon le relevé des tickets, qui envoie ses
// courriels l'un après l'autre.
const sessionTimeout = time.Minute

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
	FromName           i18n.Localized
	// Subject est l'objet du courriel de connexion, possiblement décliné par langue ;
	// vide, l'objet traduit s'applique (cf. subject).
	Subject i18n.Localized
	// Brand est l'enseigne citée dans le message (branding.title).
	Brand string
}

// subject retourne l'objet du courriel : celui de la configuration s'il est
// renseigné — l'exploitant qui le fixe choisit sa formulation, y compris sa
// langue —, sinon l'objet traduit dans la langue du destinataire.
func (c Config) subject(ctx context.Context) string {
	if subject := c.Subject.Resolve(ctx); subject != "" {
		return subject
	}
	return i18n.T(ctx, "mail.magic_link.subject", "Brand", c.Brand)
}

// tlsConfig est la configuration TLS commune au TLS implicite et à STARTTLS.
func (c Config) tlsConfig() *tls.Config {
	return &tls.Config{
		ServerName:         c.Host,
		InsecureSkipVerify: c.InsecureSkipVerify,
	}
}

// SMTPMailer implémente les ports d'envoi de courriel au dessus de net/smtp.
type SMTPMailer struct {
	cfg Config
	// timeout vaut sessionTimeout, hors tests.
	timeout time.Duration
}

// NewSMTPMailer construit l'expéditeur SMTP. La joignabilité du serveur n'est
// pas vérifiée au démarrage : une panne du relais ne doit pas empêcher edecán
// de servir les connexions par IdP.
func NewSMTPMailer(cfg Config) *SMTPMailer {
	return &SMTPMailer{cfg: cfg, timeout: sessionTimeout}
}

// langContext reconstitue un contexte de langue à partir du code transporté par
// le message : l'envoi est asynchrone, le contexte de la requête d'origine
// n'existe plus.
func langContext(lang string) context.Context {
	return i18n.WithLanguage(context.Background(), i18n.Parse(lang))
}

// render compose le message à partir des deux gabarits de nom name, dans la
// langue de ctx.
func (m *SMTPMailer) render(ctx context.Context, to, subject, name string, data any) ([]byte, error) {
	translate := func(id string, args ...any) string { return i18n.T(ctx, id, args...) }

	textTmpl, err := textTemplates.Clone()
	if err != nil {
		return nil, fmt.Errorf("clonage des gabarits texte: %w", err)
	}
	htmlTmpl, err := htmlTemplates.Clone()
	if err != nil {
		return nil, fmt.Errorf("clonage des gabarits HTML: %w", err)
	}

	var text, html bytes.Buffer
	if err := textTmpl.Funcs(texttemplate.FuncMap{"T": translate}).ExecuteTemplate(&text, name+".txt.tmpl", data); err != nil {
		return nil, fmt.Errorf("rendu du gabarit texte %s: %w", name, err)
	}
	if err := htmlTmpl.Funcs(template.FuncMap{"T": translate}).ExecuteTemplate(&html, name+".html.tmpl", data); err != nil {
		return nil, fmt.Errorf("rendu du gabarit HTML %s: %w", name, err)
	}

	var buf bytes.Buffer
	mp := multipart.NewWriter(&buf)

	from := (&mail.Address{Name: m.cfg.FromName.Resolve(ctx), Address: m.cfg.From}).String()
	headers := []string{
		"From: " + from,
		"To: " + (&mail.Address{Address: to}).String(),
		"Subject: " + mime.QEncoding.Encode("utf-8", subject),
		"Date: " + time.Now().Format(time.RFC1123Z),
		"MIME-Version: 1.0",
		// Évite les réponses automatiques d'absence (RFC 3834).
		"Auto-Submitted: auto-generated",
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
	if err := conn.SetDeadline(time.Now().Add(m.timeout)); err != nil {
		conn.Close()
		return fmt.Errorf("échéance de l'échange SMTP avec %s: %w", addr, err)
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
