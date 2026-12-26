# Ardoise

[English](README.md) · **Français**

[![CI](https://github.com/sylvainmetayer/ardoise/actions/workflows/ci.yml/badge.svg)](https://github.com/sylvainmetayer/ardoise/actions/workflows/ci.yml)
[![Licence : AGPL-3.0](https://img.shields.io/github/license/sylvainmetayer/ardoise?label=licence)](LICENSE)
[![Go](https://img.shields.io/github/go-mod/go-version/sylvainmetayer/ardoise)](go.mod)
[![Image](https://img.shields.io/badge/image-ghcr.io-blue?logo=docker)](https://github.com/sylvainmetayer/ardoise/pkgs/container/ardoise)
[![Site](https://img.shields.io/badge/site-ardoise.sylvain.dev-blue)](https://ardoise.sylvain.dev)

Un petit serveur pour partager des dépenses entre amis ou en famille, sans Nextcloud. Il
répond à l'API de Cospend 4.3.0 : l'appli Android MoneyBuster continue de marcher, il suffit
de changer l'adresse du serveur.

**[Essayer la démo](https://demo-ardoise.sylvain.dev)** : sans compte, données inventées, remise à zéro chaque heure.

![Les dépenses d'un projet](site/src/images/depenses-fr-sombre.webp)

## Pourquoi

L'auteur quitte Nextcloud, et [Cospend](https://github.com/julien-nc/cospend-nc) (de Julien
Veyssier) ne vit pas sans lui. Ardoise est un serveur autonome, un binaire Go et un fichier
SQLite, qui parle la même API : on peut y pointer
[MoneyBuster](https://f-droid.org/packages/net.eneiluj.moneybuster/) (aussi de Julien
Veyssier, [sources](https://gitlab.com/eneiluj/moneybuster)). Le code est écrit de zéro
d'après le comportement de l'API de Cospend, sans reprise de son code. Un grand merci à
Julien Veyssier pour ces deux outils.

Ce qu'il fait, en bref : projets (qu'on peut archiver), catégories et moyens de paiement à soi, dépenses avec répartitions à la main, soldes et plan de
remboursement, partages par compte et liens d'invité, une photo ou un PDF joint à une dépense, statistiques, export CSV, export et import JSON complets d'un projet, dépenses
répétées, notifications ntfy, français et anglais. La visite guidée avec captures est sur
**[ardoise.sylvain.dev](https://ardoise.sylvain.dev)**.

## Essayer en local

Récupérer le binaire (statique, pour Linux, macOS et Windows) sur la
[page des releases](https://github.com/sylvainmetayer/ardoise/releases/latest), ou avec
[mise](https://mise.jdx.dev) :

```sh
mise use -g github:sylvainmetayer/ardoise
ardoise version
```

Puis le lancer :

```sh
ardoise serve -db ardoise.db -dev-user alice
```

Ou le construire avec Go (version dans [`go.mod`](go.mod)) :

```sh
go build -o ardoise .
./ardoise serve -db ardoise.db -dev-user alice
```

Puis ouvrir <http://localhost:8080>. Le serveur crée `ardoise.db` et écoute sur `:8080`
(`-addr` pour changer). Vérification rapide : `curl localhost:8080/status.php` répond un
document JSON, `/projets` la liste des projets.

Avec Docker (non testé pour ce README, écrit d'après le `Dockerfile`) :

```sh
docker run --rm -p 8080:8080 -v ardoise:/data ghcr.io/sylvainmetayer/ardoise:main \
  serve -db /data/ardoise.db -dev-user alice
```

L'image est construite par la CI à chaque poussée sur `main` (une étiquette de version lui ajoute ses numéros). Elle tourne sous l'uid 65532,
sans shell ; la base vit dans le volume `/data`.

**`-dev-user` supprime l'authentification** : quiconque atteint le port est `alice`. C'est
pour un essai sur son propre poste, à ne jamais exposer. Ardoise n'a pas de page de
connexion ; pour un vrai usage, il faut un proxy d'authentification (sections suivantes).

## Installer avec Docker

Image : `ghcr.io/sylvainmetayer/ardoise`. Épingler une version : `0.17.3` (exactement cette
version) ou `0.17` (le dernier correctif de cette série) ; `latest` est la dernière version
publiée ; `main` est la dernière construction de la branche principale, et `sha-<commit>`
épingle une construction. Un volume, `/data`, porte la
base SQLite ; le serveur écoute sur le port 8080. N'ouvrir le port qu'au proxy, et garder
le volume sur un disque sauvegardé (l'uid 65532 doit pouvoir y écrire, `chown 65532` pour
un dossier monté) :

```sh
docker run -d --name ardoise --restart unless-stopped \
  -p 127.0.0.1:8080:8080 -v ardoise:/data \
  ghcr.io/sylvainmetayer/ardoise:0.17.3 \
  serve -db /data/ardoise.db -web-user-header Remote-User \
  -client-ip-header X-Forwarded-For -public-url https://ardoise.example
```

**Mettre à jour et revenir en arrière.** Changer l'étiquette et recréer le conteneur ; le
serveur met la base à niveau au démarrage (il ajoute des tables et des colonnes, il n'en retire
ni n'en réécrit jamais). Il ne garde aucun numéro de schéma et ne refuse pas un serveur plus
ancien : pour revenir, remettre l'étiquette précédente, rien d'autre. Un serveur plus ancien
ignore ce qu'un plus récent a ajouté (budgets, saut de répétition, totaux de ticket...) : ces
données n'y sont ni montrées ni mises à jour, et sont toujours dans le fichier à la mise à
niveau suivante. Une base neuve faite par le code actuel s'est ouverte sans erreur avec la
0.16.0 et la 0.1.0 (un essai, pas une garantie pour toute version ancienne). Avant une version
dont les notes disent que la base change, **copier le volume `/data`** (base et `pieces/`)
conteneur arrêté : c'est la seule façon sûre de revenir.

Les versions et leurs binaires portent une attestation de provenance :
`gh attestation verify <fichier> --repo sylvainmetayer/ardoise` (pour l'image :
`gh attestation verify oci://ghcr.io/sylvainmetayer/ardoise:0.17.3 --repo sylvainmetayer/ardoise`).

Donner une commande remplace celle de l'image : `-db /data/ardoise.db` est à répéter.
Options de `serve` :

| Option | Rôle | Défaut |
|---|---|---|
| `-db` | fichier SQLite (créé s'il manque) | `ardoise.db` |
| `-addr` | adresse d'écoute | `:8080` |
| `-public-url` | adresse vue du dehors, pour les liens d'invité, les codes QR et les liens ntfy | aucune |
| `-web-user-header` | en-tête où le proxy écrit l'identifiant connecté | aucun |
| `-client-ip-header` | en-tête qui porte l'adresse du client (sa dernière valeur compte), pour la limite des échecs | l'adresse de la connexion |
| `-tz` | fuseau des dates affichées et saisies | `Europe/Paris` |
| `-ntfy-lang` | langue des notifications ntfy, `fr` ou `en` | `fr` |
| `-ntfy-url` | adresse du sujet ntfy à prévenir (jeton dans `ARDOISE_NTFY_TOKEN`) | aucune |
| `-oidc-issuer`, `-oidc-client-id` | fournisseur OpenID Connect et client public (PKCE, sans secret) pour la connexion de l'appli ; son nom d'utilisateur est le compte Ardoise | aucun |
| `-demo` | serveur de démonstration ouvert à tous : refuse les pièces jointes et l'import de fichier | tout accepté |
| `-dev-user` | compte utilisé pour le web sans proxy : **aucune authentification**, sur son propre poste seulement | aucun |

**Mise à jour** : sauvegarder la base, tirer la nouvelle image, recréer le conteneur. Le
schéma de la base est mis à niveau au démarrage. **Sauvegarde** : la base est en mode WAL,
donc copier `ardoise.db` seul pendant que le serveur tourne peut perdre des écritures
récentes. Soit arrêter le conteneur et copier tout le volume, soit lancer
`sqlite3 ardoise.db ".backup 'copie.db'"` sur le fichier, depuis l'hôte. Les pièces jointes
(une photo ou un PDF par dépense, 10 Mo au plus) sont des fichiers dans un dossier `pieces` à côté de la
base, donc dans le même volume : le sauvegarder avec la base. Au démarrage, un fichier qu'aucune dépense ne désigne est rangé dans `pieces/orphelins`, jamais supprimé : à vider à la main. L'export JSON d'un
projet (réglages, section « Suivi ») sert à déplacer ou archiver un projet, mais il omet les
liens d'invité, les mots de passe d'appli, les partages et les pièces jointes : ce n'est pas une sauvegarde.

Le même formulaire d'import de `/projets` lit aussi un export CSV de **IHateMoney** ou d'un
groupe **Splitwise** (« Exporter en tableur ») ; le format est reconnu à la ligne d'en-tête.
Le nom du fichier devient le nom du projet. Un import CSV ne reprend pas ce que ces fichiers
ne portent pas ou qu'Ardoise ne sait pas tenir : plusieurs devises (le fichier est refusé),
commentaires, moyens de paiement, récurrence. IHateMoney n'écrit le poids que des personnes qui ont
payé : les autres pèsent 1, à corriger dans les réglages si besoin. Les parts inégales de Splitwise deviennent une dépense
par débiteur et une dépense à plusieurs payeurs est découpée en une dépense par payeur et par débiteur :
les soldes sont exacts, pas les lignes d'origine. La conversion est refusée si les soldes
recalculés par Ardoise diffèrent de ceux du fichier. Les formats viennent des sources publiques
des deux outils, sans essai sur un vrai export.

## Derrière un proxy d'authentification

```sh
./ardoise serve -db ardoise.db -web-user-header Remote-User \
  -client-ip-header X-Forwarded-For -public-url https://ardoise.example
```

- `-web-user-header` : l'en-tête où le proxy écrit l'identifiant connecté. Ardoise lui fait
  confiance sans vérifier : le proxy doit l'effacer des requêtes des clients et être le seul
  chemin vers Ardoise. Si Ardoise est joignable directement, n'importe qui peut envoyer cet
  en-tête et se faire passer pour n'importe qui, administrateur de chaque projet compris :
  ne la lier qu'au proxy.
- `-client-ip-header` : en-tête qui porte l'adresse du client, pour limiter les échecs (10
  par adresse sur 10 minutes, une plage IPv6 /64 comptant pour une adresse). Derrière un proxy de confiance seulement.
- `-public-url` : l'adresse vue du dehors, pour les liens d'invité et les notifications.
- `-ntfy-url` (jeton dans la variable `ARDOISE_NTFY_TOKEN`) et `-tz` sont facultatifs.

MoneyBuster se connecte avec un **mot de passe d'appli**, créé depuis « Mon compte »
(`/compte`) ou en ligne de commande, affiché une seule fois :

```sh
./ardoise app-password -db ardoise.db <compte> [libellé]
# dans le conteneur : docker exec <conteneur> /ardoise app-password -db /data/ardoise.db <compte> <appareil>
```

Dans MoneyBuster, ajouter un compte par adresse (pas « via l'appli Nextcloud »), avec
l'adresse du serveur, le nom du compte et ce mot de passe.

Deux autres façons de connecter MoneyBuster, depuis l'interface web :

- **Lien d'invité en QR code** : dans les réglages d'un projet, chaque lien d'invité montre
  aussi un lien `cospend://` et un code QR (seulement si `-public-url` est renseigné). Dans
  MoneyBuster, scanner le code (nouveau projet, scanner un code QR) ou toucher le lien : le
  téléphone rejoint le projet avec les droits de ce lien, sans compte. Le lien est le
  secret : le code QR n'est à montrer qu'à la personne concernée.
- **Connexion web intégrée** : dans MoneyBuster, ajouter un compte par adresse et choisir la
  connexion web. L'appli ouvre `/index.php/login/flow`, qui demande « connecter MoneyBuster
  au compte X ? » et, une fois validé, crée un mot de passe d'appli « MoneyBuster, <date> »
  (visible et révocable dans `/compte`) qu'elle remet à l'appli.

Ces chemins doivent atteindre Ardoise **sans** passer par la connexion du proxy, car ils
ont leur propre authentification : `/status.php`, `/ocs/v2.php/cloud/capabilities`,
`/ocs/v2.php/apps/cospend/api/v1/*`, `/index.php/apps/cospend/api/ping`,
`/index.php/apps/cospend/api/projects/*` et `/index.php/apps/cospend/apiv2/projects/*`
(liens d'invité lus par MoneyBuster), `/i/*` (liens d'invité dans un navigateur) et
`/static/*` (`/robots.txt` peut rester ouvert aussi). Tout le reste, dont `/index.php/login/flow` et les images des codes QR
(`/p/*/liens/*/qr.png`), reste derrière la connexion.

Le jeton d'un lien d'invité fait partie de l'adresse : Ardoise ne l'écrit pas dans son
journal, mais le journal d'accès du proxy le garde. Un lien, quel que soit son niveau dans
Cospend, saisit au plus des dépenses.

## Reprendre les données de Cospend

On suppose que la base MariaDB de Nextcloud tourne dans un conteneur Docker (`nextcloud_db`
par défaut) et que le script se lance sur son hôte. Rien n'est écrit dans Nextcloud.

1. Export, en lecture seule (le fichier contient toutes les dépenses : à garder privé). Le
   nom du conteneur est l'argument facultatif ; le script lit `MYSQL_ROOT_PASSWORD` et
   `MYSQL_DATABASE` dans l'environnement du conteneur.

   ```sh
   scripts/export-cospend.sh [conteneur] > export.txt
   ```

2. Découper l'export en un fichier par table (Python 3 requis) :

   ```sh
   python3 scripts/split-export.py data < export.txt
   ```

3. Importer :

   ```sh
   ./ardoise import-cospend -db ardoise.db data
   ```

   `-replace` rejoue l'import par-dessus des projets déjà présents.

L'import garde les identifiants de Cospend, puis compare les soldes de **chaque projet** à
ceux que l'export a recalculés en SQL, de façon indépendante, dans la base de Nextcloud. Si
un seul projet diffère, la commande échoue et l'import est annulé (les projets sont vidés de
la base) : corriger l'export puis le rejouer.

## Limites

Un projet personnel jeune, utilisé par le foyer de son auteur.

- Pas de comptes locaux : l'identité vient du proxy d'authentification, et MoneyBuster
  utilise des mots de passe d'appli rattachés à cette identité.
- L'interface web ne gère que l'euro.
- Pas de fédération entre serveurs.
- Montants et poids sont des nombres à virgule, comme dans Cospend ; l'arrondi ne se fait
  qu'à l'affichage. Les soldes utilisent le poids actuel du membre : changer un poids
  recalcule le passé.

## Serveur MCP, pour un assistant

Ardoise répond au [Model Context Protocol](https://modelcontextprotocol.io) sur
`/api/v1/mcp` (Streamable HTTP, sans session) : un assistant peut lire les projets, les
soldes et les dépenses, et ajouter une dépense. Il ne peut rien modifier ni supprimer. Avec
Claude Code :

```sh
claude mcp add --transport http ardoise https://ardoise.example/api/v1/mcp \
  --header "Authorization: Bearer <jeton>"
```

Le jeton est un mot de passe d'appli créé dans « Mon compte » : il ouvre tous les projets du
compte. Pour n'ouvrir qu'un projet, en lecture seule si on veut, prendre le jeton d'un lien
d'invité (la fin de son adresse). Ce que l'assistant lit (noms, libellés, commentaires,
montants) part chez l'entreprise qui le fait tourner. Par défaut, pas de connexion OAuth : le
client envoie un en-tête (l'option OAuth est plus bas).

C'est le cas des connecteurs personnalisés de claude.ai. D'après la documentation officielle, les
« en-têtes de requête » sont offerts à toutes les offres (Free, Pro, Max, Ultra, Team, Enterprise) et
`authorization` fait partie des noms acceptés d'emblée ([ajouter un
connecteur](https://claude.com/docs/connectors/custom/add-unlisted), [authentification des
connecteurs](https://claude.com/docs/connectors/building/authentication)). Le téléphone n'ajoute pas
le connecteur (« Claude Desktop et le web restent le chemin principal ») : on l'ajoute sur le web, il
sert ensuite dans l'appli mobile à la prochaine connexion.

1. Sur claude.ai, « Personnaliser » > « Connecteurs » > « Ajouter un connecteur personnalisé » :
   adresse `https://ardoise.example/api/v1/mcp`, connexion « Aucune » (ou « Pas de connexion »).
2. Dans « En-têtes de requête » : nom `authorization`, valeur `Bearer <jeton>`, obligatoire. Le mot
   `Bearer` et l'espace sont à écrire : Claude envoie la valeur telle quelle.

Les appels partent des serveurs d'Anthropic, pas de l'appareil : Ardoise doit répondre depuis
Internet sur le port 443, et `/api/v1/*` ne doit être ni derrière un écran de connexion ni limité à
certains pays. Le jeton est gardé par Anthropic ; pour couper l'accès, le
supprimer dans « Mon compte » d'Ardoise.
Sur une offre Team ou Enterprise, tout le monde partage le jeton saisi : un connecteur par personne.
Non essayé avec Ardoise de bout en bout (il faut une instance publique).

### Connexion par OAuth (facultatif)

Au lieu d'un en-tête, un client peut se connecter comme le décrit la spécification d'autorisation de
MCP (métadonnées de la ressource protégée, RFC 9728 ; métadonnées du serveur d'autorisation, RFC 8414 ;
enregistrement dynamique du client, RFC 7591 ; PKCE `S256` ; paramètre `resource`, RFC 8707). C'est
éteint par défaut : lancer le serveur avec `-mcp-oauth` et `-public-url https://ardoise.example`
(l'adresse vue du dehors, sans chemin, en https). Dans claude.ai, ajouter ensuite le connecteur avec
l'adresse `https://ardoise.example/api/v1/mcp` et laisser sa connexion sur OAuth : « Connecter » ouvre
la page d'accord (`/compte/autoriser`), où l'on choisit lecture seule ou lecture et saisie, puis
l'assistant apparaît dans « Mon compte », sous « Assistants connectés », où « Retirer » coupe son
accès tout de suite.

- La page d'accord est une page du site : elle reste derrière le proxy d'authentification. Doivent en
  revanche joindre Ardoise **sans** l'écran de connexion du proxy : `/api/v1/*` (déjà le cas pour
  l'appli), `/.well-known/oauth-protected-resource` et `/.well-known/oauth-protected-resource/*`,
  et `/.well-known/oauth-authorization-server`.
- Les adresses de retour sont limitées à `https://claude.ai/api/mcp/auth_callback` et à `http://localhost`,
  `127.0.0.1` ou `[::1]` avec un port (Claude Code, outils d'essai). Clients publics seulement, sans
  secret : un client enregistré par n'importe qui ne peut renvoyer la personne que vers l'une de ces adresses.
- Le jeton d'accès dure une heure, le jeton de renouvellement 90 jours, remplacé à chaque
  renouvellement : en rejouer un ancien coupe l'accès (il a été copié). Les deux sont gardés hachés. Un
  jeton ne vaut que sur `/api/v1/mcp`, pour la ressource à laquelle il a été émis. 20 accès au plus par compte.
- Enregistrements et échanges refusés : dix par dix minutes et par adresse.
- Le jeton manuel ci-dessus marche toujours. Pas de document de métadonnées du client (CIMD) : le serveur
  devrait aller chercher une adresse choisie par l'appelant.

## API

À côté de l'API de Cospend, Ardoise a la sienne sous `/api/v1`, décrite dans
[`api/openapi.yaml`](api/openapi.yaml) : identité, liste des projets, synchro d'un projet,
création et modification d'une dépense, pièce jointe. Elle servira à l'appli Android
([issue 5](https://github.com/sylvainmetayer/ardoise/issues/5)). Le jeton
(`Authorization: Bearer …`) est un mot de passe d'appli ou le jeton d'un lien d'invité sans
mot de passe. Derrière un proxy d'authentification, `/api/v1/*` doit atteindre Ardoise sans
passer par sa page de connexion.

Avec `-oidc-issuer` et `-oidc-client-id` (un client public, PKCE, sans secret, déclaré chez
un fournisseur OpenID Connect), l'appli peut aussi se connecter par ce fournisseur : elle
donne son code à `/api/v1/auth/oidc`, le serveur l'échange lui-même et rend un mot de passe
d'appli. Le nom d'utilisateur du fournisseur est le compte Ardoise, comme l'en-tête du
proxy sur le web : les deux doivent donner le même nom.

Sans fournisseur, l'appli propose « Se connecter par le site » : elle ouvre `/compte/appli`
dans le navigateur, la personne s'y identifie comme sur le site et confirme, et l'appli
reçoit un code à usage unique qu'elle échange sur `/api/v1/auth/code`. Se déconnecter dans
l'appli retire son mot de passe d'appli du serveur (`DELETE /api/v1/token`).

L'API gère aussi le projet : en créer un, ajouter ou modifier ses personnes, créer et retirer
ses liens d'invité, régler ses plafonds par catégorie. Partager un projet avec un autre compte
et changer un niveau d'accès restent sur le site. Une notification ntfy porte un bouton
« Appli » qui ouvre le projet dans l'appli Android.

### L'appli Android

L'appli (dossier `android/`, Android 13 au moins) garde une copie des projets sur le téléphone :
elle se lit et se remplit sans réseau, et envoie les saisies au retour de la connexion. Elle ne
parle qu'à un serveur Ardoise en HTTPS.

Chaque version est une release GitHub nommée « Ardoise Android X.Y.Z » (étiquette
`android-vX.Y.Z`) avec son APK signé `ardoise-X.Y.Z.apk` et un `checksums.txt`. Pour l'installer
et la tenir à jour avec [Obtainium](https://obtainium.imranr.dev/) :

1. « Ajouter une appli », adresse `https://github.com/sylvainmetayer/ardoise`.
2. Dans « Filtrer les titres de release par expression régulière », mettre `^Ardoise Android` :
   les releases du serveur (`vX.Y.Z`) sont ainsi ignorées.
3. Ajouter, puis installer. Obtainium proposera les versions suivantes.

Sans Obtainium, télécharger l'APK de la release et l'ouvrir. Toutes les versions sont signées par
la même clé : une nouvelle s'installe par-dessus l'ancienne, sans rien perdre.

Au premier lancement, donner l'adresse du serveur, puis choisir la connexion qu'il propose, ou
coller un lien d'invité.

## Développement

```sh
go test ./...
gofmt -l .      # ne doit rien afficher
```

La CI lance `gofmt`, `go vet` et `go test -race`, puis construit et publie l'image. Le site
de présentation (Eleventy, français et anglais) est dans [`site/`](site/README.md).

## Licence

AGPL-3.0, voir [`LICENSE`](LICENSE).
