package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"edecan/internal/build"
	"edecan/internal/core/model"
	"edecan/internal/core/port"
)

// ErrInvalidReportComment signale un commentaire de signalement vide ou trop long.
var ErrInvalidReportComment = errors.New("commentaire de signalement vide ou trop long")

// ErrReportNotSent signale qu'aucun administrateur n'a pu être prévenu.
var ErrReportNotSent = errors.New("aucun administrateur n'a pu être prévenu du signalement")

// ReportOptions règle les signalements (cf. config.ReportsConfig).
type ReportOptions struct {
	// Recipients sont les adresses prévenues.
	Recipients []string
	// Readers sont les motifs d'adresse autorisés à télécharger une conversation
	// signalée, en plus des destinataires.
	Readers []string
	// Retention est la durée de conservation d'un signalement.
	Retention time.Duration
	BaseURL   string
}

// ReportService porte le signalement d'une conversation à un administrateur.
type ReportService struct {
	reports  port.ReportRepository
	sessions port.SessionRepository
	chat     *ChatService
	mailer   port.ReportMailer
	projects map[model.ProjectID]model.Project
	agents   map[model.AgentID]model.Agent
	matches  func(email, pattern string) bool
	opts     ReportOptions
	logger   *slog.Logger
}

func NewReportService(
	reports port.ReportRepository,
	sessions port.SessionRepository,
	chat *ChatService,
	mailer port.ReportMailer,
	projects map[model.ProjectID]model.Project,
	agents map[model.AgentID]model.Agent,
	matches func(email, pattern string) bool,
	opts ReportOptions,
	logger *slog.Logger,
) *ReportService {
	return &ReportService{
		reports: reports, sessions: sessions, chat: chat, mailer: mailer,
		projects: projects, agents: agents, matches: matches, opts: opts, logger: logger,
	}
}

// reportPurgeInterval est le délai entre deux purges, donc le retard maximal de
// l'effacement d'un signalement expiré — déjà illisible entre-temps (cf. Get).
const reportPurgeInterval = time.Hour

// PurgeReports efface les signalements plus vieux que retention, dès l'appel puis
// à intervalle régulier, jusqu'à l'annulation de ctx. Elle ne dépend pas de
// ReportService : désactiver les signalements ne doit pas faire conserver
// indéfiniment ceux qui existent.
func PurgeReports(ctx context.Context, reports port.ReportRepository, retention time.Duration, logger *slog.Logger) {
	ticker := time.NewTicker(reportPurgeInterval)
	defer ticker.Stop()
	for {
		if err := reports.DeleteBefore(ctx, time.Now().Add(-retention)); err != nil && ctx.Err() == nil {
			logger.ErrorContext(ctx, "purge des signalements expirés", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// Create enregistre le signalement de la session, qui doit appartenir à user, et
// prévient les administrateurs. L'envoi est attendu : l'utilisateur doit savoir si
// son signalement est parti. S'il n'atteint personne, rien n'est conservé.
func (s *ReportService) Create(ctx context.Context, sessionID model.SessionID, user *model.User, comment string) error {
	// Un formulaire transmet ses sauts de ligne en CRLF : comptés tels quels, ils
	// feraient refuser un texte que le navigateur a laissé saisir.
	comment = strings.TrimSpace(strings.ReplaceAll(comment, "\r\n", "\n"))
	if comment == "" || utf8.RuneCountInString(comment) > model.MaxReportCommentLength {
		return ErrInvalidReportComment
	}
	sess, err := getOwnedSession(ctx, s.sessions, sessionID, user.ID)
	if err != nil {
		return err
	}
	messages, err := s.chat.ListMessages(ctx, sessionID, user.ID)
	if err != nil {
		return err
	}

	now := time.Now()
	project := s.projects[sess.ProjectID]
	var content bytes.Buffer
	encoder := json.NewEncoder(&content)
	encoder.SetIndent("", "  ")
	// Le fichier est lu par un humain : « < » n'a pas à y devenir « \u003c ».
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(exportConversation(sess, messages, project, s.agents[project.AgentID], user, comment, now)); err != nil {
		return fmt.Errorf("export de la conversation signalée: %w", err)
	}
	token, err := newShareToken()
	if err != nil {
		return err
	}

	// Un utilisateur qui ferme la page après l'envoi ne doit pas interrompre
	// celui-ci à mi-chemin.
	ctx = context.WithoutCancel(ctx)
	report := &model.ConversationReport{Token: string(token), SessionID: sessionID, Content: content.Bytes(), CreatedAt: now}
	if err := s.reports.Save(ctx, report); err != nil {
		return err
	}

	if !s.notify(ctx, port.ReportMail{
		ReporterName:  user.DisplayName,
		ReporterEmail: user.Email,
		Project:       project.Name,
		Title:         sess.Title,
		Comment:       comment,
		URL:           strings.TrimRight(s.opts.BaseURL, "/") + "/reports/" + report.Token,
		ExpiresAt:     now.Add(s.opts.Retention),
	}) {
		if err := s.reports.Delete(ctx, report.ID); err != nil {
			s.logger.ErrorContext(ctx, "suppression du signalement non transmis", "error", err)
		}
		return ErrReportNotSent
	}
	return nil
}

// notify prévient tous les destinataires et indique si l'un d'eux au moins l'a
// été. Les envois sont simultanés : l'utilisateur les attend.
func (s *ReportService) notify(ctx context.Context, mail port.ReportMail) bool {
	errs := make([]error, len(s.opts.Recipients))
	var sending sync.WaitGroup
	for i, to := range s.opts.Recipients {
		sending.Go(func() {
			mail := mail
			mail.To = to
			errs[i] = s.mailer.SendReport(ctx, mail)
		})
	}
	sending.Wait()

	sent := false
	for i, err := range errs {
		if err != nil {
			s.logger.ErrorContext(ctx, "envoi d'un signalement", "recipient", s.opts.Recipients[i], "error", err)
			continue
		}
		sent = true
	}
	return sent
}

// CanRead indique si email peut télécharger les conversations signalées.
func (s *ReportService) CanRead(email string) bool {
	if email == "" {
		return false
	}
	for _, recipient := range s.opts.Recipients {
		if strings.EqualFold(recipient, email) {
			return true
		}
	}
	for _, pattern := range s.opts.Readers {
		// matches ne met en minuscules que l'adresse.
		if s.matches(email, strings.ToLower(pattern)) {
			return true
		}
	}
	return false
}

// Get retourne le signalement désigné par token, si user peut le lire.
func (s *ReportService) Get(ctx context.Context, token string, user *model.User) (*model.ConversationReport, error) {
	if !s.CanRead(user.Email) {
		return nil, ErrForbidden
	}
	report, err := s.reports.FindByToken(ctx, token)
	if err != nil {
		return nil, err
	}
	if report == nil || time.Since(report.CreatedAt) > s.opts.Retention {
		return nil, ErrNotFound
	}
	return report, nil
}

// conversationExport est le format du fichier téléchargé. Version change quand
// une évolution le rend incompatible.
type conversationExport struct {
	Version  int              `json:"version"`
	Edecan   string           `json:"edecan_version"`
	Report   exportedReport   `json:"report"`
	Project  exportedProject  `json:"project"`
	Agent    exportedAgent    `json:"agent"`
	Session  exportedSession  `json:"session"`
	Messages []exportedRecord `json:"messages"`
}

type exportedReport struct {
	Comment   string    `json:"comment"`
	Name      string    `json:"reporter_name"`
	Email     string    `json:"reporter_email"`
	CreatedAt time.Time `json:"created_at"`
}

type exportedProject struct {
	ID   model.ProjectID `json:"id"`
	Name string          `json:"name"`
}

// exportedAgent se limite à ce qui identifie le modèle : ni consigne ni adresse
// de service, qui relèvent de la configuration de l'instance.
type exportedAgent struct {
	ID       model.AgentID `json:"id"`
	Provider string        `json:"provider"`
	Model    string        `json:"model"`
}

type exportedSession struct {
	ID        model.SessionID  `json:"id"`
	Title     string           `json:"title"`
	Ticket    *model.TicketRef `json:"ticket,omitempty"`
	CreatedAt time.Time        `json:"created_at"`
	UpdatedAt time.Time        `json:"updated_at"`
}

type exportedRecord struct {
	ID          model.MessageID      `json:"id"`
	Role        model.MessageRole    `json:"role"`
	CreatedAt   time.Time            `json:"created_at"`
	Content     string               `json:"content"`
	Reasoning   string               `json:"reasoning,omitempty"`
	ToolCalls   []exportedToolCall   `json:"tool_calls,omitempty"`
	ToolCallID  string               `json:"tool_call_id,omitempty"`
	ToolName    string               `json:"tool_name,omitempty"`
	Attachments []exportedAttachment `json:"attachments,omitempty"`
}

type exportedToolCall struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// Arguments est l'objet JSON produit par le modèle, ou son texte brut s'il
	// n'est pas valide.
	Arguments any `json:"arguments"`
}

type exportedAttachment struct {
	Filename string `json:"filename"`
	MimeType string `json:"mime_type"`
	Size     int64  `json:"size"`
}

func exportConversation(sess *model.Session, messages []*model.Message, project model.Project, agent model.Agent, user *model.User, comment string, at time.Time) conversationExport {
	export := conversationExport{
		Version: 1,
		Edecan:  build.LongVersion,
		Report:  exportedReport{Comment: comment, Name: user.DisplayName, Email: user.Email, CreatedAt: at},
		Project: exportedProject{ID: sess.ProjectID, Name: project.Name},
		Agent:   exportedAgent{ID: project.AgentID, Provider: agent.Provider, Model: agent.Model},
		Session: exportedSession{
			ID: sess.ID, Title: sess.Title, Ticket: sess.ConvertedTicketRef,
			CreatedAt: sess.CreatedAt, UpdatedAt: sess.UpdatedAt,
		},
		Messages: make([]exportedRecord, 0, len(messages)),
	}
	for _, m := range messages {
		record := exportedRecord{
			ID: m.ID, Role: m.Role, CreatedAt: m.CreatedAt, Content: m.Content, Reasoning: m.Reasoning,
			ToolCallID: m.ToolCallID, ToolName: m.ToolName,
		}
		for _, call := range m.ToolCalls {
			exported := exportedToolCall{ID: call.ID, Name: call.Name, Arguments: call.Arguments}
			if json.Valid([]byte(call.Arguments)) {
				exported.Arguments = json.RawMessage(call.Arguments)
			}
			record.ToolCalls = append(record.ToolCalls, exported)
		}
		for _, a := range m.Attachments {
			record.Attachments = append(record.Attachments, exportedAttachment{Filename: a.Filename, MimeType: a.MimeType, Size: a.Size})
		}
		export.Messages = append(export.Messages, record)
	}
	return export
}
