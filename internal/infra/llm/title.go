package llm

import (
	"context"
	"fmt"
	"regexp"
	"strings"

	"github.com/bornholm/genai/llm"

	"edecan/internal/core/model"
	"edecan/internal/i18n"
)

// SuggestTitle propose un titre court à partir des premiers échanges.
//
// Les échanges sont cités dans un unique message plutôt que rejoués comme une
// conversation : face à une question, le modèle serait tenté d'y répondre au
// lieu de la titrer. Pour la même raison, le prompt système de l'agent n'est
// pas transmis — il décrit un rôle de support, pas cette tâche.
func (a *ChatAgent) SuggestTitle(ctx context.Context, agent model.Agent, history []model.Message) (string, error) {
	var transcript strings.Builder
	for _, m := range model.ConversationOnly(history) {
		role := "assistant"
		if m.Role == model.MessageRoleUser {
			role = "user"
		}
		fmt.Fprintf(&transcript, "<%s>\n%s\n</%s>\n", role, strings.TrimSpace(m.Content), role)
	}

	resp, err := a.client.ChatCompletion(ctx,
		llm.WithMessages(
			llm.NewMessage(llm.RoleSystem, i18n.T(ctx, "prompt.title")),
			llm.NewMessage(llm.RoleUser, transcript.String()),
		),
		extraFieldsOpt(agent.ExtraFields),
	)
	if err != nil {
		return "", fmt.Errorf("génération du titre: %w", err)
	}
	return cleanTitle(resp.Message().Content()), nil
}

var (
	// thinkBlock retire le raisonnement que certains modèles écrivent dans leur
	// réponse elle-même.
	thinkBlock = regexp.MustCompile(`(?s)<think>.*?(</think>|$)`)
	// titleLabel retire l'étiquette que les modèles ajoutent volontiers devant
	// le titre, bien que la consigne demande le titre seul.
	titleLabel = regexp.MustCompile(`(?i)^(titre|title|título)\s*:\s*`)
)

// cleanTitle extrait le titre de la réponse du modèle : première ligne non
// vide, sans étiquette, guillemets, marques Markdown ni point final.
func cleanTitle(content string) string {
	content = thinkBlock.ReplaceAllString(content, "")
	for _, line := range strings.Split(content, "\n") {
		line = strings.Trim(line, " \t\r*_#`")
		line = titleLabel.ReplaceAllString(line, "")
		line = strings.Trim(line, " \t\u00a0\u202f*_`\"«»“”")
		line = strings.TrimSuffix(line, ".")
		if line != "" {
			return line
		}
	}
	return ""
}
