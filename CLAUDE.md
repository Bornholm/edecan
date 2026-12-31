# CLAUDE.md

This file provides guidance to Claude Code (claude.ai/code) when working with code in this repository.

## Langue

Ce dépôt est francophone : commentaires, messages de log, messages d'erreur et documentation sont rédigés en français. Suivez cette convention pour tout nouveau code.

## Commandes

Toutes les commandes passent par le `Makefile`, qui installe ses outils (templ, modd…) localement sous `tools/` — pas besoin d'installation globale.

- `make run` — génère le code templ puis lance le serveur (`go run ./cmd/edecan -env .env`).
- `make watch` — boucle de dev (via `modd`) : régénère templ + rebuild + relance à chaque changement de `.go`, `.templ`, `.css`, `config.yaml` ou `.env`.
- `make build` — binaire dans `./bin/edecan` (CGO désactivé, SQLite en pur Go via `ncruces/go-sqlite3`).
- `make generate` — régénère les `*_templ.go` depuis les `*.templ`. **À relancer après toute modification d'un `.templ`** ; ne jamais éditer un `*_templ.go` à la main.
- `make test` — `go test ./...`.
- `make vet` — `go vet ./...`.
- `make purge` — supprime les fichiers `*.db*` locaux.

Lancer un seul test : `go test ./internal/infra/llm/ -run TestNomDuTest -v`.

Prérequis au premier lancement : `make config.yaml` (copie `config.yaml.dist`) puis un `.env` fournissant les variables référencées dans la config.

## Architecture

Application Go monolithique : chat de support piloté par LLM avec agents configurables, adossé à un backend de tickets externe (Gitea/GitHub) comme source de vérité. Rendu HTML server-side (templ) avec interactions HTMX-like ; pas de SPA.

L'architecture est **hexagonale (ports & adapters)**, avec une règle stricte de dépendances : le domaine ne dépend jamais de l'infrastructure.

- `internal/core/model` — entités du domaine (Agent, Session, Message, Ticket, User, Role…). Aucune dépendance externe.
- `internal/core/port` — interfaces (ports) : `ChatAgent`, `TicketBackend`, les `*Repository`, `AttachmentStore`. **Aucun type de ce package ne doit importer une lib d'infra.**
- `internal/core/service` — logique métier orchestrant les ports (`ChatService`, `TicketService`, `HandoverService`, `AuthService`). **C'est ici que se fait l'autorisation par projet/rôle** — jamais dans les backends ni les repositories.
- `internal/infra` — adaptateurs concrets implémentant les ports : `llm/` (agents LLM via `bornholm/genai` + MCP), `persistence/gorm/` (SQLite), `ticket/gitea` et `ticket/github`, `attachment/` (local ou S3).
- `internal/http` — `handler/` (routes), `view/` (templates templ + composants), `static/` (CSS embarqué via `embed`).
- `internal/auth` — sessions par cookie, OIDC/OAuth2, résolution de rôle par pattern d'email.
- `internal/registry` — **point de câblage central** : `registry.Build(ctx, cfg)` transforme la config en instances concrètes (agents → clients LLM, backends de tickets, stores de pièces jointes, projets, IdP). Toute nouvelle brique configurable se branche via un `xxxFromConfig` ici.

Le `main.go` reste volontairement plat : il ouvre la DB, appelle `registry.Build`, instancie les services et déclare les routes explicitement sur deux mux (`/login` + statiques publics, tout le reste derrière `auth.RequireAuth`).

### Modèle de configuration

Tout se configure en YAML (`config.yaml`, gabarit dans `config.yaml.dist`). Le chargement (`internal/config/load.go`) **interpole les variables d'environnement** `${VAR}` et `${VAR:-défaut}` — une variable référencée sans défaut et absente provoque un échec fail-fast. Les secrets (clés API, tokens, `session_secret`) passent donc par `.env`, jamais en clair dans le YAML.

Concepts clés reliés par nom/slug dans la config : un **Project** référence un **Agent** (par nom) et un **TicketBackend** (par nom), et définit ses **membership rules** (pattern d'email → rôle `user`/`support`, le rôle le plus élevé gagne).

### Points d'attention structurants

- **Cloisonnement par utilisateur** : les méthodes de `SessionRepository` / `MessageRepository` DOIVENT filtrer par utilisateur *au niveau de la requête SQL*, jamais par filtrage applicatif a posteriori. Un User ne voit que ses sessions/tickets ; un Support voit tout le projet.
- **Tickets** : le backend externe est l'unique source de vérité, edecán ne persiste aucun contenu de ticket. Seul un `TicketMapping` (session ↔ issue ↔ user) est stocké localement. Les pièces jointes sont proxifiées en flux, jamais écrites sur le disque d'edecán.
- **MCP par session** : un agent avec serveurs MCP ouvre **une connexion MCP distincte par session de chat**. Le `ctx` passé à `ChatAgent.StreamReply` doit porter une `port.MCPIdentity` (`WithMCPIdentity`) ; elle est lue à chaque requête HTTP MCP et permet de templater les en-têtes des serveurs pour scoper leurs ressources (ex. un bac à sable shell par session). Supprimer une session appelle `ForgetSession` pour libérer la connexion.
- **Streaming du chat** : le consommateur du channel `<-chan ChatChunk` DOIT le lire jusqu'à fermeture ou annulation de `ctx`, sous peine de fuite de goroutine.
- **Assets statiques** : `internal/http/static` assemble `css/styles.css` (ses `@import` sont résolus au démarrage, une seule profondeur admise), compresse chaque fichier et l'adresse par l'empreinte de son contenu. Dans un gabarit, une URL d'asset passe **toujours** par `static.URL("css/styles.css")` : écrite en dur, elle ne porterait pas de version et serait revalidée à chaque page. Les polices sont embarquées (`static/fonts`), aucune ressource tierce n'est chargée.
- **Budget de contexte des outils** : trois bornes protègent la réponse finale du contexte que les outils accumulent. `max_tool_result_bytes` (16 Ko) coupe un résultat isolé trop volumineux et **signale la troncature au modèle** — une coupe silencieuse le ferait citer un extrait tronqué comme s'il était complet. `max_tool_context_bytes` (64 Ko) borne leur **cumul** sur une génération : la borne par appel ne suffit pas, une dizaine d'appels sous cette borne saturant tout de même la fenêtre (mesuré en production : 92k tokens de prompt, réponse vide côté modèle, et un `400` du fournisseur sur un autre backend pour le même motif). `minConclusionTokens` relève enfin le budget de complétion de la seule réponse de conclusion. Le diagnostic de ces cas dépend entièrement des journaux : `logCompletionFailure` (taille et composition du contexte, plus les métadonnées OpenRouter que `APIError.Error()` masque) et `logEmptyCompletion` (tokens consommés) — sans eux, un échec de génération ne laisse aucune trace exploitable.
- **Champs supplémentaires d'agent** : `extra_fields` (config d'agent) est recopié tel quel dans le corps JSON de **toutes** les complétions de l'agent — un paramètre de routage comme le `cost_tier` de l'auto-router d'OpenRouter n'a de sens que s'il vaut aussi pour les requêtes que l'utilisateur ne voit pas (boucle d'outils, conclusion, résumé, brouillon de ticket) ; d'où `extraFieldsOpt` appliqué à chaque site d'appel. Seuls les adaptateurs genai `openai` et `mistral` propagent ces champs : l'adaptateur `openrouter` construit une requête typée qui les perdrait sans un mot, donc `config.Validate` refuse la combinaison au chargement et renvoie vers `provider: openai` + `base_url: https://openrouter.ai/api/v1` (API compatible).
- **Contenu vide ≠ modèle muet** : une complétion sans contenu a plusieurs causes, qu'il faut distinguer avant de conclure au silence. Le modèle peut avoir redemandé un outil (`resp.ToolCalls()` non vide : il n'a pas essayé de répondre) ou avoir **rédigé sa réponse dans son canal de raisonnement** en laissant `content` vide — mesuré en production avec `xiaomi/mimo-v2.5`, dont le raisonnement portait la réponse attendue mot pour mot pendant que l'utilisateur voyait « L'agent n'a produit aucune réponse ». D'où les variantes de `conclusionAttempts` (consigne textuelle → `ToolChoiceNone` → raisonnement désactivé), réordonnées par `orderFallbacks` selon le symptôme : chaque variante coûte une complétion, soit des dizaines de secondes d'attente. `logEmptyCompletion` journalise `tool_calls`, `reasoning_len` et un extrait borné du raisonnement — sans ce dernier, la cause est restée invisible à travers quatre déploiements.
- **Clôture de la boucle d'outils** : `streamWithTools` ne rend jamais la main sans réponse ni erreur. Trois conditions la closent — plafond d'itérations, deadline du contexte approchant (`concludeMargin` réserve du budget pour conclure), réponse vide du modèle — et toutes passent par la même consigne de conclusion. Un chunk sans contenu ni erreur remonterait au handler comme une génération réussie muette : encart « aucune réponse produite » trompeur et aucune trace en production. Corollaire côté handler : à l'expiration du contexte, le `select` de `StreamReply` peut voir le canal fermé *avant* `ctx.Done()` — le `fatalErr` est donc repris depuis `ctx.Err()` après la boucle, sans quoi un dépassement de délai s'affiche comme une réponse vide.
- **Tours d'outils persistés** : les allers-retours outil↔LLM sont enregistrés comme messages (`MessageRoleTool` + `Message.ToolCalls`) et rejoués dans le contexte du modèle par `toLLMMessages` — sans quoi l'agent oublie dès le message suivant ce que ses recherches ont retourné. Ils sont remontés au handler via `ChatChunk.ToolTurn`, persistés uniquement par `FinalizeReply` (une génération qui échoue ne laisse aucune trace partielle), et **jamais affichés ni partagés** (`Message.IsToolTurn`). Tout code qui reconstruit un contexte LLM doit préserver l'appariement appel↔résultat : un tour dépareillé est écarté, sinon le provider rejette la requête.
- **Pièces jointes de conversation** : un utilisateur joint des fichiers à son message (`model.MessageAttachment`, table dédiée). Les octets vont dans le `port.AttachmentStore` désigné par `server.chat_media_store` — le même que les médias d'outils —, la base ne gardant que les métadonnées ; sans magasin configuré, la fonctionnalité est absente de bout en bout (`ChatService.AttachmentsEnabled`). Ce que le modèle en reçoit dépend du type (`model.MessageAttachment.Kind`) : image transmise en multimodal, fichier texte inséré dans le message, tout autre format simplement mentionné — et les fichiers trop volumineux retombent sur la mention (`maxImageContextBytes` / `maxTextContextBytes`). L'accès à une pièce jointe suit celui de sa session (`sessionVisibleTo`, partagé avec les médias d'outils) : propriétaire, ou public si la conversation est partagée — auquel cas elle est aussi **affichée** dans la vue publique. Le handover les téléverse vers le ticket créé puis en insère les liens dans le corps (`handler.attachSessionFiles`), comme la création directe.
- **Arrêt et réédition** : `handler.streamRegistry` indexe les générations en cours par session (état en mémoire, propre au processus) pour que `POST .../stop` puisse annuler le contexte d'un flux SSE ouvert par une autre requête. Un arrêt *demandé* conserve ce qui a été produit (finalisé sur un contexte détaché) là où une annulation subie n'écrit rien. `ChatService.EditUserMessage` réécrit un message utilisateur et **rembobine** la conversation à ce point (`MessageRepository.DeleteAfter`) ; le handler coupe d'abord la génération en cours **et attend sa fin** (`activeStream.wait`), sans quoi sa réponse s'écrirait après le rembobinage.
- **Suivi des tickets par courriel** (`notifications`, désactivé par défaut) : `service.TicketNotifier` relève périodiquement les tickets modifiés auprès du backend et écrit au demandeur lors d'une réponse du support ou d'une clôture. Relevé plutôt que capture à la source, car le support répond souvent dans l'outil de tickets lui-même. `model.TicketFollowUp` (dernier état et dernier commentaire connus) est le seul état conservé, sans contenu de ticket ; il n'avance qu'après un envoi réussi, et `TicketService.SetStatus` y note *avant* l'appel au backend ce que le demandeur fait lui-même, pour ne pas lui écrire à propos de sa propre action.
