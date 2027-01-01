# Edecán

_Un aide de camp pour votre support utilisateur._

> **Avertissement**
>
> Edecán est en développement actif. L'API et le format de configuration peuvent changer sans préavis.

## Fonctionnalités

- Chat de support tenu par des agents LLM configurables, avec outils MCP. Chaque session de chat ouvre sa propre connexion MCP, ce qui permet de cloisonner les ressources des serveurs, un bac à sable shell par session par exemple.
- Page d'accueil optionnelle par projet, en Markdown localisé : servie par défaut à la connexion et au changement de projet quand elle est définie. Les personas peuvent y ajouter leurs propres sections, visibles des seuls utilisateurs correspondants.
- Escalade vers un backend de tickets [Gitea](https://gitea.io) ou [GitHub](https://github.com). Le backend reste l'unique source de vérité, Edecán ne stocke aucun contenu de ticket.
- Authentification OIDC/OAuth2, complétée à la demande par un lien magique envoyé par courriel — à usage unique, à durée de vie configurable, et émis uniquement si l'adresse correspond déjà à un projet. Le rôle de chacun (`user` ou `support`) se déduit d'un pattern d'email. Un utilisateur ne voit que ses propres sessions, le support voit tout le projet.
- Interface en français, anglais et espagnol. Les prompts des agents reçoivent la langue de l'utilisateur ; pour un agent outillé, seules les réponses la suivent — les requêtes MCP restent formulées dans la langue de la source consultée. La langue se négocie par requête (`?lang=fr|en|es`, mémorisé en cookie, sinon l'en-tête `Accept-Language`) et les traductions sont embarquées dans le binaire.
- Signalement d'une conversation (`reports`, optionnel) : l'utilisateur décrit un dysfonctionnement, les administrateurs désignés reçoivent un courriel avec un lien pour télécharger la conversation en JSON, appels et résultats d'outils compris.
- Enseigne personnalisable via `branding.title` — le nom affiché sur la page de connexion, dans le rail et dans les courriels. L'attribution « Propulsé par edecán » reste en pied de la page de connexion.
- Tout se configure dans un fichier YAML. Les secrets passent par des variables d'environnement interpolées au chargement.
- Un seul binaire Go à déployer. SQLite embarqué sans CGO, HTML rendu côté serveur avec [templ](https://templ.guide) et HTMX, pas de SPA.

## Démarrage rapide

```bash
make config.yaml   # copie config.yaml.dist, à adapter
# créer un .env avec les variables référencées dans config.yaml
make run           # génère les templates puis lance le serveur
```

Pour le développement, `make watch` relance le serveur à chaque modification.

## Personnalisation

Le nom affiché, les couleurs, les polices et le logo se changent par la configuration (`branding`), sans modifier le code : voir [docs/themes.md](docs/themes.md).

## Licence

[AGPL-3.0](LICENCE.md)
