// Package gorm fournit les implémentations GORM/SQLite des ports de
// persistance. Les modèles GORM (suffixés Row) sont volontairement séparés
// des entités du domaine (internal/core/model) afin que les tags GORM ne
// polluent pas le domaine et pour faciliter une migration future vers
// PostgreSQL sans réécriture applicative (cf. PLAN.md §Phase 2).
package gorm

import "time"

// UserRow est la projection GORM de model.User.
//
// OIDCSubject et IdPName portent un tag `column` explicite : la convention
// de nommage par défaut de GORM transforme "OIDCSubject"/"IdPName" en
// "o_id_c_subject"/"id_p_name" (acronymes non reconnus), ce qui ne
// correspond pas aux noms de colonnes utilisés dans les requêtes SQL brutes
// des repositories (cf. user_repository.go).
type UserRow struct {
	ID          uint   `gorm:"primaryKey"`
	OIDCSubject string `gorm:"column:oidc_subject;index:idx_user_idp_subject,unique"`
	IdPName     string `gorm:"column:idp_name;index:idx_user_idp_subject,unique"`
	Email       string `gorm:"index"`
	DisplayName string
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

func (UserRow) TableName() string { return "users" }

// SessionRow est la projection GORM de model.Session.
type SessionRow struct {
	ID        uint   `gorm:"primaryKey"`
	ProjectID string `gorm:"index:idx_session_project_user"`
	UserID    uint   `gorm:"index:idx_session_project_user"`
	Title     string
	// TitleAuto indique un titre rédigé par l'agent. Faux pour un titre saisi,
	// ou antérieur à cette colonne : l'un et l'autre sont définitifs.
	TitleAuto          bool `gorm:"not null;default:false"`
	Status             string
	ConvertedTicketRef *string
	CreatedAt          time.Time
	UpdatedAt          time.Time
}

func (SessionRow) TableName() string { return "sessions" }

// MessageRow est la projection GORM de model.Message.
//
// ToolCalls stocke les appels d'outils d'un message d'assistant sérialisés en
// JSON plutôt que dans une table dédiée : ils ne sont jamais interrogés
// individuellement, seulement relus en bloc pour reconstruire le contexte du
// LLM (cf. internal/infra/llm.toLLMMessages).
type MessageRow struct {
	ID         uint `gorm:"primaryKey"`
	SessionID  uint `gorm:"index"`
	Role       string
	Content    string
	Reasoning  string
	ToolCalls  string
	ToolCallID string
	ToolName   string
	CreatedAt  time.Time
}

func (MessageRow) TableName() string { return "messages" }

// TicketMappingRow est la projection GORM de model.TicketMapping.
type TicketMappingRow struct {
	ID              uint   `gorm:"primaryKey"`
	ProjectID       string `gorm:"index:idx_mapping_project"`
	TicketBackendID string `gorm:"index:idx_mapping_backend_ref,unique"`
	Ref             string `gorm:"index:idx_mapping_backend_ref,unique"`
	RequesterID     uint   `gorm:"index"`
	SessionID       *uint
	CreatedAt       time.Time
	Lang            string
	// Suivi du ticket (cf. model.TicketFollowUp).
	KnownStatus    string
	StatusRevision int
	LastCommentID  string
	LastCommentAt  time.Time
	CheckedAt      time.Time
}

func (TicketMappingRow) TableName() string { return "ticket_mappings" }

// SharedConversationRow est la projection GORM de model.SharedConversation.
// Token porte un index unique (le jeton est la clé d'accès publique) ;
// SessionID est indexé pour retrouver un partage actif existant.
type SharedConversationRow struct {
	ID        uint   `gorm:"primaryKey"`
	Token     string `gorm:"uniqueIndex"`
	SessionID uint   `gorm:"index"`
	CreatedBy uint
	SharedAt  time.Time
	RevokedAt *time.Time
}

func (SharedConversationRow) TableName() string { return "shared_conversations" }

// MagicLinkRow est la projection GORM de model.MagicLink. TokenHash porte un
// index unique : c'est la seule clé de résolution d'un lien reçu par courriel.
type MagicLinkRow struct {
	ID         uint   `gorm:"primaryKey"`
	TokenHash  string `gorm:"uniqueIndex"`
	Email      string `gorm:"index"`
	ExpiresAt  time.Time
	ConsumedAt *time.Time
	CreatedAt  time.Time
}

func (MagicLinkRow) TableName() string { return "magic_links" }

// ChatMediaRow est la projection GORM de model.ChatMedia. Ref porte un index
// unique : c'est la clé d'accès publique du média (cf. route
// /chat/media/{ref}) ; SessionID est indexé pour purger les médias d'une
// session supprimée. Le contenu binaire n'est pas stocké ici — il vit dans le
// port.AttachmentStore, Ref étant la référence qu'il a produite.
type ChatMediaRow struct {
	ID        uint   `gorm:"primaryKey"`
	SessionID uint   `gorm:"index"`
	Ref       string `gorm:"uniqueIndex"`
	MimeType  string
	Alt       string
	ToolName  string
	CreatedAt time.Time
}

func (ChatMediaRow) TableName() string { return "chat_media" }

// MessageAttachmentRow est la projection GORM de model.MessageAttachment. Ref
// porte un index unique : c'est la clé d'accès publique de la pièce jointe
// (cf. route /chat/attachments/{ref}). MessageID et SessionID sont indexés,
// l'un pour hydrater un fil, l'autre pour collecter ou purger les pièces
// jointes d'une session sans passer par ses messages. Le contenu binaire n'est
// pas stocké ici — il vit dans le port.AttachmentStore.
type MessageAttachmentRow struct {
	ID        uint   `gorm:"primaryKey"`
	MessageID uint   `gorm:"index"`
	SessionID uint   `gorm:"index"`
	Ref       string `gorm:"uniqueIndex"`
	Filename  string
	MimeType  string
	Size      int64
	CreatedAt time.Time
}

func (MessageAttachmentRow) TableName() string { return "message_attachments" }

// ConversationReportRow est la projection GORM de model.ConversationReport.
type ConversationReportRow struct {
	ID        uint   `gorm:"primaryKey"`
	Token     string `gorm:"uniqueIndex"`
	SessionID uint
	Content   []byte
	CreatedAt time.Time `gorm:"index"`
}

func (ConversationReportRow) TableName() string { return "conversation_reports" }
