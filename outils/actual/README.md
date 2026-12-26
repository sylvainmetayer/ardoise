# D'Actual Budget vers Ardoise

Relève les opérations d'[Actual Budget](https://actualbudget.org) dont la note contient `#ardoise` et les dépose dans
la boîte à trier d'un projet. Rien ne devient une dépense tant que le compte du jeton ne l'a pas coché dans Ardoise
(liste des dépenses → « opérations à trier »).

Un passage par lancement, à planifier (toutes les heures, par exemple) :

```sh
docker run --rm --env-file actual.env ghcr.io/sylvainmetayer/ardoise-actual:main
```

| Variable | Contenu |
|---|---|
| `ACTUAL_URL` | adresse du serveur Actual |
| `ACTUAL_API_KEY` | clé d'API du budget : Settings → General → Security → API keys |
| `ACTUAL_SYNC_ID` | Settings → Show advanced settings → Sync ID |
| `ACTUAL_ENCRYPTION_PASSWORD` | seulement si le budget est chiffré de bout en bout |
| `ACTUAL_DAYS` | ancienneté maximale des opérations, 60 jours par défaut |
| `ARDOISE_URL` | adresse d'Ardoise |
| `ARDOISE_TOKEN` | mot de passe d'appli du compte qui triera (« Mon compte ») |
| `ARDOISE_PROJECT` | identifiant du projet, celui de l'adresse `/p/<projet>` |

- Une opération découpée : marquer la mère prend le total, marquer une part ne prend qu'elle.
- Les rentrées d'argent sont laissées de côté. Une opération déjà triée n'est plus proposée, même modifiée dans Actual.
- Le budget est téléchargé dans `/tmp` à chaque passage, puis effacé.
- La version de `@actual-app/api` doit suivre celle du serveur : trop ancienne, elle refuse d'ouvrir le budget.

Tests : `npm ci --ignore-scripts && npm test` (un budget inventé, sans serveur).
