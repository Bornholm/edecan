// Command edecan démarre la plateforme de support L1 assistée par LLM
// (cf. SPEC.md, PLAN.md).
package main

import (
	"context"
	"flag"
	"log/slog"
	"net/http"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/joho/godotenv"

	"edecan/internal/auth"
	"edecan/internal/build"
	"edecan/internal/config"
	"edecan/internal/core/model"
	"edecan/internal/core/service"
	"edecan/internal/http/handler"
	"edecan/internal/http/static"
	"edecan/internal/http/view/layout"
	"edecan/internal/i18n"
	"edecan/internal/infra/mail"
	gormrepo "edecan/internal/infra/persistence/gorm"
	"edecan/internal/registry"
)

func main() {
	configPath := flag.String("config", "config.yaml", "chemin du fichier de configuration YAML")
	envPath := flag.String("env", "", "chemin d'un fichier .env à charger dans l'environnement avant de lire la configuration (optionnel)")
	flag.Parse()

	logger := slog.New(slog.NewTextHandler(os.Stdout, nil))
	logger.Info("edecán", "version", build.ShortVersion, "build", build.LongVersion)

	if *envPath != "" {
		// godotenv.Load ne remplace pas les variables déjà présentes dans
		// l'environnement réel — celles-ci restent prioritaires sur le
		// fichier .env (utile en production, cf. SPEC §Sécurité).
		if err := godotenv.Load(*envPath); err != nil {
			logger.Error("chargement du fichier .env", "path", *envPath, "error", err)
			os.Exit(1)
		}
	}

	cfg, err := config.Load(*configPath)
	if err != nil {
		logger.Error("chargement de la configuration", "error", err)
		os.Exit(1)
	}

	// Enseigne appliquée avant tout rendu : les vues la lisent directement
	// (cf. layout.BrandTitle).
	layout.SetBrandTitle(cfg.Branding.Title)
	if cfg.Branding.Theme != "" {
		if err := static.LoadTheme(os.DirFS(cfg.Branding.Theme)); err != nil {
			logger.Error("chargement du thème (branding.theme)", "path", cfg.Branding.Theme, "error", err)
			os.Exit(1)
		}
	}

	db, err := gormrepo.Open(cfg.Server.SQLitePath)
	if err != nil {
		logger.Error("ouverture de la base SQLite", "error", err)
		os.Exit(1)
	}

	ctx := context.Background()

	users := gormrepo.NewUserRepository(db)
	sessions := gormrepo.NewSessionRepository(db)
	messages := gormrepo.NewMessageRepository(db)
	ticketMappings := gormrepo.NewTicketMappingRepository(db)
	shares := gormrepo.NewShareRepository(db)
	magicLinks := gormrepo.NewMagicLinkRepository(db)
	chatMedia := gormrepo.NewChatMediaRepository(db)
	messageAttachments := gormrepo.NewMessageAttachmentRepository(db)

	// Stockage des médias renvoyés par les outils MCP — construit avant le
	// registre, qui le branche sur chaque agent. Laissé non configuré
	// (server.chat_media_store vide), l'agent ne conserve aucune image : il
	// peut alors la décrire, jamais la montrer.
	// Le même magasin sert aux fichiers joints par les utilisateurs à leurs
	// messages : mêmes octets à conserver, même mode d'accès (référence opaque
	// servie sous autorisation de session).
	var chatMediaService *service.ChatMediaService
	var attachmentService *service.AttachmentService
	mediaStore, err := registry.NewAttachmentStore(cfg, cfg.Server.ChatMediaStore)
	if err != nil {
		logger.Error("construction du stockage des médias de chat", "error", err)
		os.Exit(1)
	}
	if mediaStore != nil {
		chatMediaService = service.NewChatMediaService(chatMedia, mediaStore, sessions, shares)
		attachmentService = service.NewAttachmentService(messageAttachments, mediaStore, sessions, shares)
	} else {
		logger.Warn("aucun stockage de médias de chat configuré (server.chat_media_store) — les images renvoyées par les outils MCP ne pourront pas être affichées, et les utilisateurs ne pourront pas joindre de fichiers à leurs messages")
	}

	buildOpts := []registry.BuildOption{}
	if chatMediaService != nil {
		buildOpts = append(buildOpts, registry.WithToolMediaStore(chatMediaService))
	}

	reg, err := registry.Build(ctx, cfg, buildOpts...)
	if err != nil {
		logger.Error("construction du registre (projets/agents/backends/OIDC)", "error", err)
		os.Exit(1)
	}

	authService := service.NewAuthService(users)
	chatService := service.NewChatService(sessions, messages, reg.ProjectByID, reg.Agents, reg.ChatAgents, reg.Personas, auth.MatchesPattern,
		service.WithChatMedia(chatMedia),
		service.WithAttachments(messageAttachments, mediaStore),
	)
	ticketService := service.NewTicketService(reg.TicketBackends, reg.TicketPolicies, ticketMappings, sessions, reg.ProjectByID, reg.Personas, auth.MatchesPattern)
	handoverService := service.NewHandoverService(sessions, messages, reg.ProjectByID, reg.Agents, reg.ChatAgents, ticketService)
	shareService := service.NewShareService(shares, sessions, messages,
		service.WithShareAttachments(messageAttachments),
	)

	secure := strings.HasPrefix(cfg.Server.BaseURL, "https://")
	sessionStore := auth.NewCookieSessionStore([]byte(cfg.Server.SessionSecret), users, secure)

	// Signalement de conversation — optionnel, comme les autres envois de courriel.
	reports := gormrepo.NewReportRepository(db)
	reportRetention := time.Duration(cfg.ReportSender().RetentionDays) * 24 * time.Hour
	go service.PurgeReports(ctx, reports, reportRetention, logger)
	var reportService *service.ReportService
	if cfg.Reports.Enabled {
		sender := cfg.ReportSender()
		if sender.SMTP.InsecureSkipVerify {
			logger.Warn("vérification du certificat SMTP désactivée — les signalements transitent vers un serveur dont l'identité n'est pas garantie",
				"host", sender.SMTP.Host)
		}
		reportService = service.NewReportService(
			reports, sessions, chatService,
			newMailer(sender.From, sender.FromName, sender.SMTP),
			reg.ProjectByID, reg.Agents, auth.MatchesPattern,
			service.ReportOptions{
				Recipients: sender.Recipients,
				Readers:    sender.Readers,
				Retention:  reportRetention,
				BaseURL:    cfg.Server.BaseURL,
			},
			logger,
		)
	}

	// Authentification par lien magique — optionnelle : laissée désactivée,
	// magicLinkService reste nil et ses routes ne sont pas enregistrées.
	var magicLinkService *service.MagicLinkService
	if cfg.MagicLink.Enabled {
		ttlSeconds := cfg.MagicLink.TTLSeconds
		if ttlSeconds == 0 {
			ttlSeconds = config.DefaultMagicLinkTTLSeconds
		}
		if cfg.MagicLink.SMTP.InsecureSkipVerify {
			logger.Warn("vérification du certificat SMTP désactivée — le lien de connexion transite vers un serveur dont l'identité n'est pas garantie",
				"host", cfg.MagicLink.SMTP.Host)
		}
		mailer := mail.NewSMTPMailer(mail.Config{
			Host:               cfg.MagicLink.SMTP.Host,
			Port:               cfg.MagicLink.SMTP.Port,
			Username:           cfg.MagicLink.SMTP.Username,
			Password:           cfg.MagicLink.SMTP.Password,
			Encryption:         cfg.MagicLink.SMTP.Encryption,
			InsecureSkipVerify: cfg.MagicLink.SMTP.InsecureSkipVerify,
			From:               cfg.MagicLink.From,
			FromName:           cfg.MagicLink.FromName,
			Subject:            cfg.MagicLink.Subject,
			Brand:              layout.BrandTitle,
		})
		// Un lien n'est émis que pour une adresse déjà membre d'un projet —
		// l'appartenance est résolue par le registre, à partir de la config —, ou
		// autorisée à lire les conversations signalées.
		isMember := func(email string) bool {
			return len(reg.ProjectsForEmail(email)) > 0 || reportService != nil && reportService.CanRead(email)
		}
		magicLinkService = service.NewMagicLinkService(
			magicLinks, mailer, isMember,
			strings.TrimSuffix(cfg.Server.BaseURL, "/"),
			time.Duration(ttlSeconds)*time.Second,
			logger,
		)
	}

	// Suivi des tickets par courriel — optionnel, comme le lien magique.
	if cfg.Notifications.Enabled {
		sender := cfg.NotificationSender()
		if sender.SMTP.InsecureSkipVerify {
			logger.Warn("vérification du certificat SMTP désactivée — les courriels de suivi de ticket transitent vers un serveur dont l'identité n'est pas garantie",
				"host", sender.SMTP.Host)
		}
		canAccess := func(email string, projectID model.ProjectID) bool {
			return slices.ContainsFunc(reg.ProjectsForEmail(email), func(a registry.ProjectAccess) bool {
				return a.Project.ID == projectID
			})
		}
		notifier := service.NewTicketNotifier(
			reg.TicketBackends, ticketMappings, users,
			newMailer(sender.From, sender.FromName, sender.SMTP),
			canAccess, cfg.Server.BaseURL, logger,
		)
		go notifier.Run(ctx, time.Duration(sender.PollIntervalSeconds)*time.Second)
	}

	// Réglages de résilience du streaming SSE — valeurs par défaut sûres si le
	// YAML ne les renseigne pas (fail-safe, cf. config.Default*).
	generationTimeoutSeconds := cfg.Server.GenerationTimeoutSeconds
	if generationTimeoutSeconds == 0 {
		generationTimeoutSeconds = config.DefaultGenerationTimeoutSeconds
	}
	heartbeatSeconds := cfg.Server.SSEHeartbeatSeconds
	if heartbeatSeconds == 0 {
		heartbeatSeconds = config.DefaultSSEHeartbeatSeconds
	}

	h := &handler.Handlers{
		Registry:                reg,
		SessionStore:            sessionStore,
		Secure:                  secure,
		AuthService:             authService,
		ChatService:             chatService,
		TicketService:           ticketService,
		HandoverService:         handoverService,
		ShareService:            shareService,
		ReportService:           reportService,
		ChatMediaService:        chatMediaService,
		AttachmentService:       attachmentService,
		MagicLinkService:        magicLinkService,
		MagicLinkLabel:          cfg.MagicLink.Label,
		BaseURL:                 cfg.Server.BaseURL,
		Logger:                  logger,
		TicketCardsCache:        handler.NewTicketCardsCache(),
		StreamGenerationTimeout: time.Duration(generationTimeoutSeconds) * time.Second,
		StreamHeartbeat:         time.Duration(heartbeatSeconds) * time.Second,
	}

	mux := http.NewServeMux()

	// Routes publiques — aucune session requise.
	mux.HandleFunc("GET /login", h.LoginPage)
	mux.HandleFunc("GET /auth/{idp}/start", h.StartAuth)
	mux.HandleFunc("GET /auth/{idp}/callback", h.Callback)
	if magicLinkService != nil {
		mux.HandleFunc("POST /auth/magic-link", h.RequestMagicLink)
		mux.HandleFunc("GET /auth/magic-link/callback", h.MagicLinkCallback)
	}
	mux.HandleFunc("POST /logout", h.Logout)
	mux.HandleFunc("GET /share/{token}", h.PublicShareHandler)
	// Médias renvoyés par les outils MCP : hors RequireAuth, car une même URL
	// doit valoir dans la conversation privée comme dans sa vue partagée.
	// L'autorisation est vérifiée média par média (cf. ChatMediaHandler).
	mux.HandleFunc("GET /chat/media/{ref}", h.ChatMediaHandler)
	mux.HandleFunc("GET /chat/attachments/{ref}", h.ChatAttachmentHandler)
	mux.Handle("GET /static/", static.Handler())
	// Hors RequireAuth : le handler exige lui-même une session, pour ramener au
	// signalement un administrateur qui doit d'abord se connecter.
	if reportService != nil {
		mux.HandleFunc("GET /reports/{token}", h.DownloadReport)
	}

	// Routes protégées — aucune ressource accessible sans session valide
	// (SPEC §Sécurité).
	protected := http.NewServeMux()
	protected.HandleFunc("GET /", h.Home)

	protected.HandleFunc("GET /projects/{slug}/home", h.ProjectHome)
	protected.HandleFunc("GET /projects/{slug}/chat", h.ChatHome)
	protected.HandleFunc("POST /projects/{slug}/chat/sessions", h.NewSession)
	protected.HandleFunc("GET /projects/{slug}/chat/sessions", h.SearchSessions)
	protected.HandleFunc("GET /projects/{slug}/chat/{sessionID}", h.SessionView)
	protected.HandleFunc("POST /projects/{slug}/chat/{sessionID}/messages", h.PostMessage)
	protected.HandleFunc("GET /projects/{slug}/chat/{sessionID}/messages/{messageID}", h.MessageView)
	protected.HandleFunc("GET /projects/{slug}/chat/{sessionID}/messages/{messageID}/edit", h.EditMessageForm)
	protected.HandleFunc("POST /projects/{slug}/chat/{sessionID}/messages/{messageID}/edit", h.EditMessage)
	protected.HandleFunc("GET /projects/{slug}/chat/{sessionID}/stream", h.StreamReply)
	protected.HandleFunc("POST /projects/{slug}/chat/{sessionID}/stop", h.StopReply)
	protected.HandleFunc("POST /projects/{slug}/chat/{sessionID}/retry", h.RetryReply)
	protected.HandleFunc("POST /projects/{slug}/chat/{sessionID}/delete", h.DeleteSession)
	protected.HandleFunc("GET /projects/{slug}/chat/{sessionID}/title", h.SessionTitle)
	protected.HandleFunc("POST /projects/{slug}/chat/{sessionID}/title", h.RenameSession)
	protected.HandleFunc("GET /projects/{slug}/chat/{sessionID}/title/edit", h.RenameSessionForm)
	protected.HandleFunc("POST /projects/{slug}/chat/{sessionID}/title/auto", h.AutoTitle)
	protected.HandleFunc("GET /projects/{slug}/chat/{sessionID}/handover/modal", h.HandoverModalHandler)
	protected.HandleFunc("POST /projects/{slug}/chat/{sessionID}/handover/draft", h.HandoverDraftHandler)
	protected.HandleFunc("POST /projects/{slug}/chat/{sessionID}/handover", h.HandoverSubmit)
	protected.HandleFunc("POST /projects/{slug}/chat/{sessionID}/share", h.ShareCreateHandler)
	protected.HandleFunc("POST /projects/{slug}/chat/{sessionID}/share/revoke", h.ShareRevokeHandler)
	if reportService != nil {
		protected.HandleFunc("GET /projects/{slug}/chat/{sessionID}/report", h.ReportForm)
		protected.HandleFunc("POST /projects/{slug}/chat/{sessionID}/report", h.SubmitReport)
	}

	protected.HandleFunc("GET /projects/{slug}/tickets", h.TicketsList)
	protected.HandleFunc("GET /projects/{slug}/tickets/count", h.TicketCount)
	protected.HandleFunc("GET /projects/{slug}/tickets/new", h.NewTicketFormHandler)
	protected.HandleFunc("POST /projects/{slug}/tickets", h.CreateTicket)
	protected.HandleFunc("GET /projects/{slug}/tickets/{ref}", h.TicketDetailHandler)
	protected.HandleFunc("POST /projects/{slug}/tickets/{ref}/comments", h.AddCommentHandler)
	protected.HandleFunc("POST /projects/{slug}/tickets/{ref}/status", h.SetStatusHandler)
	protected.HandleFunc("POST /projects/{slug}/tickets/{ref}/delete", h.DeleteTicketMappingHandler)
	protected.HandleFunc("GET /projects/{slug}/tickets/{ref}/attachments/{id}", h.DownloadAttachmentHandler)

	mux.Handle("/", auth.RequireAuth(sessionStore)(protected))

	// La négociation de langue enveloppe tout le routeur : chaque rendu templ
	// lit son localisateur dans le contexte de la requête (cf. internal/i18n).
	root := i18n.Middleware(mux)

	logger.Info("démarrage du serveur", "addr", cfg.Server.Addr)
	if err := http.ListenAndServe(cfg.Server.Addr, root); err != nil {
		logger.Error("serveur HTTP", "error", err)
		os.Exit(1)
	}
}

// newMailer construit l'expéditeur des courriels de suivi et de signalement.
func newMailer(from string, fromName i18n.Localized, smtp config.SMTPConfig) *mail.SMTPMailer {
	return mail.NewSMTPMailer(mail.Config{
		Host:               smtp.Host,
		Port:               smtp.Port,
		Username:           smtp.Username,
		Password:           smtp.Password,
		Encryption:         smtp.Encryption,
		InsecureSkipVerify: smtp.InsecureSkipVerify,
		From:               from,
		FromName:           fromName,
		Brand:              layout.BrandTitle,
	})
}
