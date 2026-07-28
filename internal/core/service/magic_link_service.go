package service

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"edecan/internal/core/model"
	"edecan/internal/core/port"
)

// magicLinkTokenBytes est la taille de l'entropie du jeton de connexion
// (256 bits, encodés en base64url) — le lien est une capacité
// d'authentification complète, il ne doit pas être devinable.
const magicLinkTokenBytes = 32

// MagicLinkIdPName identifie, côté model.User, les comptes créés par lien
// magique — le même espace de nommage que les IdP OIDC/OAuth2, dont le nom
// est validé comme identifiant de configuration et ne peut donc pas entrer en
// collision avec ce libellé.
const MagicLinkIdPName = "magic-link"

// ErrInvalidMagicLink signale un lien inconnu, expiré, déjà consommé, ou dont
// l'adresse n'est plus membre d'aucun projet. Ces cas sont volontairement
// indiscernables : le porteur d'un lien invalide n'apprend rien.
var ErrInvalidMagicLink = errors.New("lien de connexion invalide ou expiré")

// MagicLinkService porte l'authentification par lien à usage unique envoyé
// par courriel — voie alternative aux IdP OIDC/OAuth2.
//
// Règle centrale : un lien n'est émis que si l'adresse saisie correspond aux
// règles d'appartenance d'au moins un projet (isMember). Le lien magique
// n'est donc pas un moyen d'inscription — il n'ouvre l'accès qu'à des
// personnes déjà autorisées par la configuration.
type MagicLinkService struct {
	links  port.MagicLinkRepository
	mailer port.MagicLinkMailer
	// isMember indique si une adresse relève d'au moins un projet — injecté
	// par l'appelant (cf. registry.Registry.ProjectsForEmail) pour que le
	// domaine ne dépende pas de la configuration.
	isMember func(email string) bool
	baseURL  string
	ttl      time.Duration
	logger   *slog.Logger
}

func NewMagicLinkService(
	links port.MagicLinkRepository,
	mailer port.MagicLinkMailer,
	isMember func(email string) bool,
	baseURL string,
	ttl time.Duration,
	logger *slog.Logger,
) *MagicLinkService {
	return &MagicLinkService{
		links:    links,
		mailer:   mailer,
		isMember: isMember,
		baseURL:  baseURL,
		ttl:      ttl,
		logger:   logger,
	}
}

// RequestLink émet et expédie un lien de connexion pour rawEmail, si et
// seulement si cette adresse est membre d'un projet. Dans le cas contraire,
// l'appel réussit sans rien envoyer : l'appelant doit afficher le même
// message dans les deux cas, faute de quoi le formulaire de connexion
// devient un oracle révélant qui a un compte.
//
// C'est aussi pourquoi l'expédition SMTP est faite en arrière-plan : le temps
// de réponse ne doit pas davantage trahir l'existence du destinataire.
func (s *MagicLinkService) RequestLink(ctx context.Context, rawEmail, lang string) error {
	email := normalizeEmail(rawEmail)
	if email == "" {
		return nil
	}

	// Purge opportuniste : les jetons expirés n'ont plus aucune utilité, et
	// aucune tâche de fond n'existe pour les nettoyer.
	if err := s.links.DeleteExpired(ctx, time.Now()); err != nil {
		s.logger.WarnContext(ctx, "purge des liens de connexion expirés", "error", err)
	}

	if !s.isMember(email) {
		return nil
	}

	token, err := newMagicLinkToken()
	if err != nil {
		return err
	}

	link := &model.MagicLink{
		TokenHash: hashMagicLinkToken(token),
		Email:     email,
		ExpiresAt: time.Now().Add(s.ttl),
		CreatedAt: time.Now(),
	}
	if err := s.links.Save(ctx, link); err != nil {
		return err
	}

	mail := port.MagicLinkMail{
		To:        email,
		URL:       s.baseURL + "/auth/magic-link/callback?token=" + token,
		ExpiresAt: link.ExpiresAt,
		Lang:      lang,
	}
	go func() {
		// Contexte propre : la requête HTTP qui a déclenché l'envoi est déjà
		// terminée quand le relais SMTP répond.
		sendCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
		defer cancel()
		if err := s.mailer.SendMagicLink(sendCtx, mail); err != nil {
			// L'adresse n'est pas journalisée en clair : les journaux ne
			// doivent pas devenir la liste des utilisateurs du service.
			s.logger.ErrorContext(sendCtx, "envoi du lien de connexion", "error", err)
		}
	}()

	return nil
}

// Consume échange un jeton reçu par courriel contre l'adresse authentifiée,
// et marque le lien comme utilisé (usage unique). L'appartenance à un projet
// est revérifiée : la configuration a pu changer depuis l'émission.
func (s *MagicLinkService) Consume(ctx context.Context, token string) (string, error) {
	if token == "" {
		return "", ErrInvalidMagicLink
	}

	link, err := s.links.FindByTokenHash(ctx, hashMagicLinkToken(token))
	if err != nil {
		return "", err
	}
	now := time.Now()
	if link == nil || !link.IsUsable(now) {
		return "", ErrInvalidMagicLink
	}
	if !s.isMember(link.Email) {
		return "", ErrInvalidMagicLink
	}

	link.ConsumedAt = &now
	if err := s.links.Save(ctx, link); err != nil {
		return "", err
	}
	return link.Email, nil
}

// normalizeEmail aligne la casse et les espaces sur ce qui est comparé aux
// patterns d'appartenance (cf. auth.MatchesPattern, qui minusculise déjà son
// entrée) — l'adresse stockée doit correspondre à celle qui sera réévaluée à
// chaque requête.
func normalizeEmail(email string) string {
	return strings.ToLower(strings.TrimSpace(email))
}

// newMagicLinkToken produit un jeton aléatoire base64url (sans padding), sûr
// pour une URL.
func newMagicLinkToken() (string, error) {
	buf := make([]byte, magicLinkTokenBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("génération du jeton de connexion: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

// hashMagicLinkToken condense le jeton pour le stockage. Un SHA-256 nu suffit
// ici, contrairement à un mot de passe : le jeton porte 256 bits d'entropie,
// aucune attaque par dictionnaire n'est envisageable.
func hashMagicLinkToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}
