package model

import "time"

// MCPTransport identifie le mode de communication avec un serveur MCP.
type MCPTransport string

const (
	// MCPTransportHTTP : serveur distant en Streamable HTTP (URL + Headers).
	MCPTransportHTTP MCPTransport = "http"
	// MCPTransportStdio : serveur local lancé en sous-processus, dialoguant
	// sur stdin/stdout (Command + Args + Env).
	MCPTransportStdio MCPTransport = "stdio"
)

// MCPServer référence un serveur d'outils MCP accessible à l'agent.
type MCPServer struct {
	Name      string
	Transport MCPTransport
	// URL, Headers : transport HTTP.
	URL     string
	Headers map[string]string
	// Command, Args, Env : transport stdio. Env ajoute des variables à
	// l'environnement du sous-processus.
	Command string
	Args    []string
	Env     map[string]string
}

// Agent est une configuration LLM (system prompt + serveurs MCP + paramètres
// modèle) référencée par un projet (SPEC §Glossaire).
type Agent struct {
	ID       AgentID
	Provider string
	Model    string
	// BaseURL pointe vers un endpoint compatible alternatif (gateway interne,
	// proxy, déploiement auto-hébergé) ; vide ⇒ URL par défaut du provider.
	BaseURL      string
	SystemPrompt string
	MCPServers   []MCPServer
	// SummaryModel est le modèle utilisé pour le résumé automatique de
	// contexte (SPEC §Chat, point 11). Vide ⇒ réutiliser Model.
	SummaryModel string
	// MaxCompletionTokens borne la longueur de chaque réponse générée par
	// l'agent (cf. config.AgentConfig.MaxCompletionTokens).
	MaxCompletionTokens int
	// MaxSequentialToolCalls borne le nombre d'allers-retours outil↔LLM
	// enchaînés avant qu'une réponse ne soit forcée pour l'utilisateur
	// (cf. config.AgentConfig.MaxSequentialToolCalls).
	MaxSequentialToolCalls int
	// ToolTimeout borne la durée d'exécution d'un appel d'outil MCP isolé — au
	// delà, l'appel est abandonné et signalé comme échoué (l'agent poursuit
	// avec une réponse dégradée plutôt que de pendre indéfiniment). 0 ⇒ pas de
	// borne (cf. config.AgentConfig.ToolTimeoutSeconds).
	ToolTimeout time.Duration
	// MaxToolResultBytes borne le texte qu'un appel d'outil peut injecter dans
	// le contexte du modèle ; au delà, le résultat est coupé et sa troncature
	// signalée au modèle. 0 ou négatif ⇒ aucune borne
	// (cf. config.AgentConfig.MaxToolResultBytes).
	MaxToolResultBytes int
	// MaxToolContextBytes borne le cumul des résultats d'outils d'une même
	// génération ; une fois ce budget épuisé, la boucle d'outils est close et
	// l'agent conclut avec ce qu'il a collecté. 0 ou négatif ⇒ aucune borne
	// (cf. config.AgentConfig.MaxToolContextBytes).
	MaxToolContextBytes int
	// ReasoningEffort, s'il est non vide, demande au modèle d'exposer son
	// raisonnement au niveau d'effort donné (minimal|low|medium|high|xhigh).
	// Vide ⇒ non demandé, mais un raisonnement spontanément renvoyé par le
	// modèle reste affiché (cf. config.AgentConfig.ReasoningEffort).
	ReasoningEffort string
	// ExtraFields est injecté tel quel dans le corps de chaque requête de
	// complétion, pour les paramètres propres à un fournisseur qu'edecán ne
	// modélise pas (ex. le bloc `plugins` de l'auto-router d'OpenRouter et son
	// `cost_tier`). Nil ⇒ rien n'est ajouté
	// (cf. config.AgentConfig.ExtraFields).
	ExtraFields map[string]any
}
