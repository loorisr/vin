# Ma cave

Application pour suivre les bouteilles de sa cave à vin, depuis un téléphone. C'est la petite sœur de [suivi-stocks](https://github.com/loorisr/suivi-stocks), réduite à l'essentiel.

- **Entrées et sorties** en scannant le code-barres, ou à la main avec les boutons − et + de la liste. Un mouvement s'annule d'une touche.
- **Fiche** : nom, couleur, millésime, appellation, région, prix, note et code-barres.
- **Avis personnel** : aimé ou pas aimé, et un commentaire libre (qui a offert la bouteille, par exemple). La recherche porte aussi sur les commentaires.
- **Préremplissage** du nom, de la couleur, de l'appellation et de la région après un scan, grâce à [Open Food Facts](https://fr.openfoodfacts.org).
- **Statistiques** par couleur et par région : ce qui est en cave et sa valeur, ou ce qui en est sorti depuis un an.
- **PWA** installable sur Android et iPhone. Hors ligne, les dernières quantités restent consultables.

Un seul binaire en pur Go (sans CGO, SQLite compris) dans une image `scratch`, pour amd64, arm64 et arm/v7.

## Déployer

```sh
docker compose up -d --build
```

L'application répond sur <http://localhost:8081> (suivi-stocks occupe 8080).

Un push sur `main` publie aussi l'image `ghcr.io/loorisr/vin`. Pour l'utiliser au lieu de compiler : `docker login ghcr.io -u loorisr` avec un jeton qui a le droit `read:packages`, tant que le paquet est privé, puis `docker compose pull && docker compose up -d`.

### HTTPS

Les navigateurs n'autorisent **la caméra et l'installation de la PWA qu'en HTTPS**. Sans HTTPS, on photographie le code-barres ou on le saisit.

- **Vous avez déjà un reverse proxy** (celui de suivi-stocks, par exemple) : faites-le pointer vers le port 8081.
- **Sinon**, Caddy est fourni : `SITE=cave.example.com docker compose --profile https up -d`. Il lui faut les ports 80 et 443.

### Accès

L'application **n'a pas de mot de passe** : toute personne qui peut l'ouvrir peut modifier la cave. Gardez-la sur le réseau local ou derrière un VPN, ou ajoutez une authentification dans le reverse proxy.

### Réglages

À mettre dans un fichier `.env` à côté de `compose.yaml`.

| Variable | Défaut | Rôle |
|---|---|---|
| `PORT` | `8081` | Port publié par `compose.yaml` |
| `SITE` | `localhost` | Adresse servie par Caddy (profil `https`) |
| `OPENFOODFACTS` | `on` | `off` pour n'envoyer aucun code-barres à Open Food Facts ni à Open Prices |
| `OPENFOODFACTS_CONTACT` | | E-mail joint à ces requêtes : [Open Food Facts le demande](https://openfoodfacts.github.io/documentation/docs/Product-Opener/api/#authentication) pour prévenir avant de bloquer une application |
| `WINEAPI_KEY` | | Clé [WineAPI](https://wineapi.io), pour chercher les notes |

### Sauvegarder

```sh
docker compose stop app
docker compose cp app:/data/cave.db .
docker compose start app
```

## Millésimes

Un producteur garde souvent le même code-barres d'une année à l'autre. Un code peut donc correspondre à plusieurs vins de la cave : l'application demande alors lequel. C'est aussi pourquoi le millésime n'est jamais prérempli.

Pour ajouter une autre année d'un vin connu, scannez-le et touchez « Ajouter un autre millésime ».

## Prix et notes

Les deux se saisissent à la main. « Chercher le prix et la note » remplit les champs vides quand une source connaît le vin, et indique d'où vient chaque valeur.

- **Prix** : dernier prix relevé en magasin, hors promotion, dans [Open Prices](https://prices.openfoodfacts.org), à partir du code-barres. Cette base collaborative ne connaît que quelques centaines de vins, surtout de grande distribution.
- **Note** : moyenne des avis dans [WineAPI](https://wineapi.io), à partir du nom, de la couleur et du millésime. Il faut une clé, gratuite pour un usage personnel (100 requêtes par jour, une par recherche).

La plupart des notes valent pour tous les millésimes d'un vin : c'est alors indiqué. L'application n'accepte une note que si le producteur et la cuvée correspondent au nom saisi. Si rien n'est trouvé, un nom plus complet aide (« Côtes du Rhône Guigal » plutôt que « Côtes du Rhône »). WineAPI est en bêta et ne connaît pas tous les vins. Elle annonce aussi des prix, mais n'en avait pour aucun des vins essayés.

Vivino n'a pas d'API publique, et celle de Wine-Searcher est payante (plusieurs centaines de dollars par mois).

## Statistiques

- Une bouteille sortie compte comme telle pendant un an. « Annuler » efface le mouvement, et donc la sortie.
- Un nombre de bouteilles corrigé dans la fiche n'est ni une entrée, ni une sortie.
- Supprimer un vin l'efface aussi des statistiques. Pour un vin fini, laissez-le à zéro : il passe dans « Épuisés ».

## Développer

```sh
go run .        # http://localhost:8080, données dans ./data
go test ./...
```

L'interface est dans `web/`, sans étape de build. `web/appellations.json` associe les appellations aux régions ; le serveur et l'interface s'en servent tous les deux.

Le décodeur de codes-barres `web/vendor/zxing` est [zxing-wasm](https://github.com/Sec-ant/zxing-wasm) 3.1.9 (licence MIT), repris de suivi-stocks. Les données d'Open Food Facts et d'Open Prices sont sous licence [ODbL](https://opendatacommons.org/licenses/odbl/1.0/).
