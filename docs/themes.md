# Thèmes

Un thème habille edecán aux couleurs d'une organisation : couleurs, polices, arrondis et logo. C'est un répertoire extérieur à edecán, désigné par la configuration :

```yaml
branding:
  title: "Support Exemple"
  theme: "/etc/edecan/theme"
```

Il est lu au démarrage. Le modifier demande donc de redémarrer edecán.

## Contenu du répertoire

| Fichier | Rôle |
| --- | --- |
| `theme.css` | Obligatoire. Chargée après la feuille d'edecán, elle redéfinit ses jetons. |
| `logo.svg`, `logo.webp` ou `logo.png` | Optionnel. Remplace le pictogramme du rail (28 px de haut) et de la page de connexion (44 px). Le nom (`branding.title`) reste affiché à côté. |
| Polices et images | Optionnelles, dans l'arborescence de votre choix. |

Seuls les fichiers `.css`, `.woff2`, `.woff`, `.ttf`, `.otf`, `.svg`, `.png`, `.webp`, `.jpg` et `.jpeg` sont servis, et ils sont publics : la page de connexion en a besoin. Les fichiers cachés sont ignorés. Tous sont chargés en mémoire au démarrage : n'y laissez que ce que le thème emploie.

Dans `theme.css`, les `url()` sont relatives à la feuille qui les contient, et ne peuvent viser que des fichiers du thème. `@import './autre.css';` est admis en tête de `theme.css`, avant toute autre règle (`@layer` compris), sans condition (`print`, `layer`…) et sur un seul niveau. Un fichier introuvable ou un `@import` distant empêche edecán de démarrer, avec un message qui le nomme.

## Exemple

```css
@font-face {
  font-family: 'Ma Police';
  src: url('fonts/ma-police.woff2') format('woff2');
  font-weight: 400 700;
  font-display: swap;
}

:root {
  --font-sans: 'Ma Police', system-ui, sans-serif;
  --radius-md: 4px;
}

:root,
[data-theme="dark"] {
  --color-primary: #6fc7e2;
  --color-primary-hover: #8fd4e9;
  --color-primary-active: #5996b0;
  --fg-on-primary: #0f2f3f;
}

[data-theme="light"] {
  --color-primary: #1f6e92;
  --color-primary-hover: #1b6488;
  --color-primary-active: #174f6d;
  --fg-on-primary: #ffffff;
}
```

Le mode sombre est celui par défaut, et l'utilisateur peut passer au mode clair : un thème doit définir les deux.

## Jetons

Les jetons, leurs valeurs et leurs commentaires sont dans [`internal/http/static/css/tokens`](../internal/http/static/css/tokens) :

- `colors.css` : fonds (`--bg-*`), textes (`--fg-*`), couleur principale (`--color-primary*`), bordures (`--border-*`), états (`--color-success*`, `--color-warning*`, `--color-error*`, `--color-info*`), statuts et rôles (`--status-*`, `--role-*`), code (`--bg-code`, `--fg-code`, `--border-code`) ;
- `typography.css` : familles, corps, graisses ;
- `spacing.css` : espacements et arrondis (`--radius-*`) ;
- `effects.css` : ombres, halo et anneau de focus.

`--fg-on-primary` est la couleur du texte posé sur `--color-primary`. Elle doit rester lisible sur ce fond : au moins 4,5:1 de contraste.

Un jeton peut n'être redéfini que dans une zone, par exemple `.edc-rail { --bg-surface: #0f2f3f; }` pour un rail sombre en mode clair.

Avec un thème, edecán ne précharge plus sa propre police. Un thème qui la garde fonctionne ; elle s'affiche seulement un peu plus tard à la première visite.

Tenez-vous-en aux jetons. Une règle qui vise les classes d'edecán fonctionne, mais ces classes peuvent changer d'une version à l'autre.
