# Ardoise

Partage de dépenses, hors de Nextcloud, compatible avec l'API de Cospend 4.3.0 : l'appli
Android MoneyBuster s'y connecte en changeant seulement l'adresse du serveur.

État : lots 1 et 2 de l'analyse du besoin (modèle, import depuis Cospend avec contrôle des
soldes, routes de Cospend). Pas encore d'interface web, de récurrence ni de notifications.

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

## Choix à connaître

- Montants et poids en nombres à virgule, comme Cospend ; l'arrondi ne se fait qu'à l'affichage.
- Les soldes utilisent le poids actuel du membre : changer un poids recalcule le passé.
- Les routes d'invité (`…/public/projects/<jeton>/<mot de passe>`) et les comptes sont limités
  à 10 échecs par adresse sur 10 minutes. Derrière un proxy, donner `-client-ip-header`.
- Le journal ne contient que la route reconnue, jamais le chemin réel (jeton, mot de passe).
- Code écrit de zéro d'après le comportement de l'API de Cospend, sans reprise de son code.

## Licence

AGPL-3.0, voir `LICENSE`.
