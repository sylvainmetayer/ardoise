# Ardoise

Partage de dépenses, hors de Nextcloud, compatible avec l'API de Cospend 4.3.0 : l'appli
Android MoneyBuster s'y connecte en changeant seulement l'adresse du serveur.

État : lots 1 à 6 de l'analyse du besoin. Reste le déploiement (image, rôle Ansible, bascule
depuis Nextcloud).

## Commandes

```sh
go build -o ardoise .
./ardoise import-cospend -db ardoise.db <dossier d'export>   # -replace pour rejouer
./ardoise app-password -db ardoise.db <compte> [libellé]     # affiche le mot de passe, une seule fois
./ardoise serve -db ardoise.db -addr :8080
go test ./...
```

## Reprendre les données de Cospend

1. Sur l'hôte du conteneur de base de Nextcloud : `scripts/export-cospend.sh > export.txt`
   (lecture seule ; le fichier contient toutes les dépenses, à garder privé).
2. `python3 scripts/split-export.py data < export.txt`
3. `./ardoise import-cospend -db ardoise.db data`

L'import garde les identifiants de Cospend, puis compare les soldes de chaque projet à ceux
recalculés en SQL dans la base de Nextcloud. Un écart fait échouer la commande.

## Essayer avec MoneyBuster

1. `./ardoise app-password -db ardoise.db <ton identifiant Nextcloud>`
2. `./ardoise serve -db ardoise.db -addr :8080` sur une machine joignable par le téléphone.
3. Dans MoneyBuster : ajouter un compte par adresse (pas « via l'appli Nextcloud »), avec
   `http://<adresse de la machine>:8080`, l'identifiant et le mot de passe d'appli.

## Interface web

Pages rendues par le serveur, utilisables sans JavaScript, installables sur téléphone (PWA).
Ardoise n'a pas de page de connexion : l'identité vient d'un proxy d'authentification.

```sh
./ardoise serve -db ardoise.db -web-user-header Remote-User   # derrière le proxy
./ardoise serve -db ardoise.db -dev-user <compte>             # essai sur un poste, sans authentification
```

`-web-user-header` fait confiance à l'en-tête : le proxy doit l'effacer des requêtes des
clients, et Ardoise ne doit être joignable que par lui. Les routes de MoneyBuster (`/ocs/`,
`/index.php/`, `/status.php`) gardent leur propre authentification par mot de passe d'appli.

Ce que le web sait faire :

- projets, dépenses (recherche, filtres), soldes et plan de remboursement, saisie avec
  répartitions à la main, personnes et parts ;
- partages par compte avec quatre niveaux, liens d'invité (`/i/<jeton>`) rattachés à une
  personne, en lecture ou en saisie, retirables ;
- mots de passe d'appli pour MoneyBuster, créés et retirés depuis « Mon compte » ;
- statistiques par personne, catégorie, mois et moyen de paiement, corbeille, journal des
  actions, export CSV ;
- dépenses répétées (créées au démarrage puis chaque heure, jours manqués rattrapés) ;
- notifications ntfy par projet, sans montant ni libellé ;
- français et anglais, selon le navigateur ou le choix fait dans les réglages.

```sh
./ardoise serve -db ardoise.db -web-user-header Remote-User \
  -public-url https://ardoise.example -ntfy-url https://ntfy.example/ardoise -tz Europe/Paris
```

Le jeton ntfy se donne par la variable `ARDOISE_NTFY_TOKEN`. Derrière un proxy qui exige une
connexion, les chemins `/i/` (invités) et `/static/` doivent passer sans elle, comme ceux de
MoneyBuster.

Le design (ardoise sombre, craie jaune, chiffres à la main) vit dans `static/` : `tokens.css`
porte toutes les couleurs et polices, `app.css` les composants. Polices Rethink Sans et
Shantell Sans (licence OFL), servies par Ardoise.

## Choix à connaître

- Montants et poids en nombres à virgule, comme Cospend ; l'arrondi ne se fait qu'à l'affichage.
- Les soldes utilisent le poids actuel du membre : changer un poids recalcule le passé.
- Les routes d'invité (`…/public/projects/<jeton>/<mot de passe>`) et les comptes sont limités
  à 10 échecs par adresse sur 10 minutes. Derrière un proxy, donner `-client-ip-header`.
- Le journal ne contient que la route reconnue, jamais le chemin réel (jeton, mot de passe).
- Code écrit de zéro d'après le comportement de l'API de Cospend, sans reprise de son code.

## Image Docker

La CI publie `ghcr.io/sylvainmetayer/ardoise:main` à chaque poussée sur `main`, après les
tests et un contrôle de l'image. La base vit dans le volume `/data` ; l'image tourne sans
droits (uid 65532) et sans shell.

```sh
docker run -d -p 8080:8080 -v ardoise:/data ghcr.io/sylvainmetayer/ardoise:main \
  serve -db /data/ardoise.db -web-user-header Remote-User -public-url https://ardoise.example
docker exec <conteneur> /ardoise app-password -db /data/ardoise.db <compte> <appareil>
```

## Licence

AGPL-3.0, voir `LICENSE`.
