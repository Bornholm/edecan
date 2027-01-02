package gorm

import (
	"fmt"
	"strings"

	"github.com/ncruces/go-sqlite3"
	"github.com/ncruces/go-sqlite3/driver"
	"github.com/ncruces/go-sqlite3/gormlite"
	"gorm.io/gorm"

	"edecan/internal/textsearch"
)

// Open ouvre la base SQLite à path et exécute les migrations automatiques.
// Utilise github.com/ncruces/go-sqlite3 (SQLite compilé en WASM, sans CGO)
// plutôt que mattn/go-sqlite3, pour des builds simples et portables.
//
// La base est ouverte en mode WAL (Write-Ahead Logging) : contrairement au
// journal rollback par défaut, WAL autorise plusieurs lecteurs concurrents en
// parallèle d'un unique rédacteur, sans erreur "database is locked". C'est ce
// qui permet à edecán de servir plusieurs utilisateurs simultanément sans
// sérialiser toutes les requêtes DB sur une seule connexion. Le busy_timeout
// fait patienter une écriture le temps qu'une autre se termine, au lieu
// d'échouer immédiatement. L'ordre des pragmas importe pour ce driver
// (busy_timeout avant journal_mode).
func Open(path string) (*gorm.DB, error) {
	dsn := fmt.Sprintf("file:%s?_pragma=busy_timeout(10000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)", path)
	sqlDB, err := driver.Open(dsn, registerFunctions)
	if err != nil {
		return nil, fmt.Errorf("ouverture sqlite %q: %w", path, err)
	}
	db, err := gorm.Open(gormlite.OpenDB(sqlDB), &gorm.Config{})
	if err != nil {
		sqlDB.Close()
		return nil, fmt.Errorf("ouverture sqlite %q: %w", path, err)
	}

	// WAL autorise les lectures concurrentes : on ouvre plusieurs connexions
	// pour que les requêtes de lecture ne se bloquent plus mutuellement. Les
	// écritures restent sérialisées par SQLite (un seul rédacteur), mais
	// attendent via le busy_timeout ci-dessus plutôt que d'échouer.
	sqlDB.SetMaxOpenConns(16)
	sqlDB.SetMaxIdleConns(16)

	if err := db.AutoMigrate(
		&UserRow{},
		&SessionRow{},
		&MessageRow{},
		&TicketMappingRow{},
		&SharedConversationRow{},
		&MagicLinkRow{},
		&ChatMediaRow{},
		&MessageAttachmentRow{},
		&ConversationReportRow{},
	); err != nil {
		return nil, fmt.Errorf("migration automatique: %w", err)
	}

	return db, nil
}

// registerFunctions ajoute à chaque connexion les fonctions SQL edc_match, qui
// indique lesquels des mots donnés un texte contient (cf. textsearch.Match), et
// edc_around, qui en donne le passage correspondant (cf. textsearch.Around) : les
// fonctions natives de SQLite ne reconnaissent la casse que des lettres ASCII, et
// rien des accents.
func registerFunctions(conn *sqlite3.Conn) error {
	err := conn.CreateFunction("edc_around", 3, sqlite3.DETERMINISTIC|sqlite3.INNOCUOUS,
		func(ctx sqlite3.Context, args ...sqlite3.Value) {
			ctx.ResultText(textsearch.Around(args[0].Text(), strings.Fields(args[1].Text()), args[2].Int()))
		})
	if err != nil {
		return err
	}
	return conn.CreateFunction("edc_match", 2, sqlite3.DETERMINISTIC|sqlite3.INNOCUOUS,
		func(ctx sqlite3.Context, args ...sqlite3.Value) {
			ctx.ResultInt64(textsearch.Match(args[0].Text(), strings.Fields(args[1].Text())))
		})
}
