package main

import (
	"context"
	"fmt"
	"log"
	"math"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Quote donne le prix et la note trouvés pour un vin, 0 s'ils sont inconnus.
// Notes dit d'où vient chaque valeur, et pour quel vin : à l'utilisateur de
// juger si c'est bien le sien.
type Quote struct {
	Price  float64  `json:"price"`  // euros par bouteille
	Rating float64  `json:"rating"` // sur 5
	Notes  []string `json:"notes"`
}

func (q *Quote) note(format string, args ...any) {
	q.Notes = append(q.Notes, fmt.Sprintf(format, args...))
}

func (q *Quote) failed(source string, err error) {
	log.Printf("%s : %v", source, err)
	q.note("%s n’a pas répondu correctement.", source)
}

// Quote cherche le prix dans Open Prices, par code-barres, et la note dans
// WineAPI, par nom, couleur et millésime.
func (l *Lookup) Quote(ctx context.Context, code string, w Wine) Quote {
	q := Quote{Notes: []string{}}
	var wg sync.WaitGroup
	var shelf *shelfPrice
	var rated *apiWine
	var errPrice, errRating error
	wg.Go(func() { shelf, errPrice = l.shelfPrice(ctx, code) })
	wg.Go(func() { rated, errRating = l.findRating(ctx, w) })
	wg.Wait()

	if shelf != nil {
		q.Price = shelf.Price
		q.note("%s relevés en magasin le %s (Open Prices).", euros(shelf.Price), shelf.Date)
	}
	if rated != nil {
		q.Rating = math.Round(rated.Rating*10) / 10
		years := "tous millésimes confondus, "
		if rated.Vintage != 0 {
			years = ""
		}
		q.note("%s/5 en moyenne sur %d avis, %spour « %s » (WineAPI).", decimal(q.Rating), rated.Count, years, rated.label())
	}
	if errPrice != nil {
		q.failed("Open Prices", errPrice)
	}
	if errRating != nil {
		q.failed("WineAPI", errRating)
	}
	if q.Rating == 0 && l.wineAPIKey == "" {
		q.note("Les notes ne sont cherchées qu’avec une clé WineAPI (voir le README).")
	}
	return q
}

/* ---------- Open Prices : prix relevés en magasin ---------- */

type shelfPrice struct {
	Price float64
	Date  string // JJ/MM/AAAA
}

// shelfPrice renvoie le dernier prix relevé en euros, hors promotion, ou nil.
func (l *Lookup) shelfPrice(ctx context.Context, code string) (*shelfPrice, error) {
	if !l.knows(code) {
		return nil, nil
	}
	var res struct {
		Items []struct {
			Price      float64  `json:"price"`
			Discounted bool     `json:"price_is_discounted"`
			Full       *float64 `json:"price_without_discount"`
			Date       string   `json:"date"`
		} `json:"items"`
	}
	err := l.getJSON(ctx, "https://prices.openfoodfacts.org/api/v1/prices?currency=EUR&order_by=-date&size=20&product_code="+code, &res)
	if err != nil {
		return nil, err
	}
	for _, item := range res.Items {
		price := item.Price
		if item.Discounted {
			if item.Full == nil {
				continue
			}
			price = *item.Full
		}
		day, err := time.Parse(time.DateOnly, item.Date)
		if price > 0 && price <= maxPrice && err == nil {
			return &shelfPrice{price, day.Format("02/01/2006")}, nil
		}
	}
	return nil, nil
}

/* ---------- WineAPI : notes des amateurs ---------- */

type apiWine struct {
	Name    string  `json:"name"`
	Winery  string  `json:"winery"`
	Region  string  `json:"region"`
	Type    string  `json:"type"`
	Vintage int     `json:"vintage"`       // 0 : tous millésimes confondus
	Rating  float64 `json:"averageRating"` // sur 5, 0 si absente
	Count   int     `json:"ratingsCount"`
}

// Ni les apéritifs ni les bières n'y figurent.
var wineAPITypes = map[string]string{"rouge": "red", "rose": "rosé", "blanc": "white", "effervescent": "sparkling"}

// findRating cherche la note de w, ou renvoie nil. La plupart des notes portent
// sur une fiche commune à toutes les années : celle du bon millésime passe
// devant si elle existe, et celle d'une autre année n'est jamais prise.
func (l *Lookup) findRating(ctx context.Context, w Wine) (*apiWine, error) {
	if l.wineAPIKey == "" || words(w.Name) == "" || (w.Color != "" && wineAPITypes[w.Color] == "") {
		return nil, nil
	}
	var res struct {
		Results []apiWine `json:"results"`
	}
	err := l.getJSON(ctx, "https://api.wineapi.io/wines/search?limit=50&q="+url.QueryEscape(w.Name), &res, "X-API-Key", l.wineAPIKey)
	if err != nil {
		return nil, err
	}
	var best *apiWine
	closest := 0
	for _, r := range res.Results {
		if r.Rating <= 0 || r.Rating > maxRating || (r.Vintage != 0 && r.Vintage != w.Vintage) || (w.Color != "" && r.Type != wineAPITypes[w.Color]) {
			continue
		}
		gap, same := r.compare(w.Name)
		if r.Vintage == 0 {
			gap += 1000 // après le bon millésime
		}
		if same && (best == nil || gap < closest) {
			best, closest = &r, gap
		}
	}
	return best, nil
}

// soft liste les mots qui ne distinguent pas deux vins à eux seuls. La couleur
// est vérifiée à part.
var soft = strings.Fields(words("le la les de du des en et au aux vin grand cuvée château domaine maison " +
	"rouge rosé blanc brut AOC AOP IGP bio"))

// rank est un classement, pas une cuvée. « Grand cru » seul, lui, compte :
// « Chablis Grand Cru » n'est pas « Chablis ».
var rank = regexp.MustCompile(`(?i)(grand )?cru classé`)

// bareWords découpe un nom de vin, sans millésime ni classement.
func bareWords(name string) []string {
	return strings.Fields(words(rank.ReplaceAllString(noise.ReplaceAllString(name, ""), "")))
}

// compare dit si w est le vin appelé name, et combien de mots sans importance
// les séparent. « Pavillon Rouge du Château Margaux » n'est pas « Château
// Margaux », et « Côtes du Rhône » n'est celui de Guigal que si Guigal le signe.
func (w apiWine) compare(name string) (gap int, same bool) {
	minor := func(word string) bool { return len(word) == 1 || slices.Contains(soft, word) }
	ours := bareWords(name)
	left := slices.Clone(ours)
	for _, word := range bareWords(w.Name) {
		if i := slices.Index(left, word); i >= 0 {
			left = slices.Delete(left, i, i+1)
			continue
		}
		if !minor(word) && (slices.Contains(ours, word) || !contains(words(w.Region), word)) {
			return 0, false
		}
		gap++
	}
	for _, word := range left {
		if contains(words(w.Winery), word) {
			continue
		}
		if !minor(word) && !contains(words(w.Region), word) {
			return 0, false
		}
		gap++
	}
	for word := range strings.FieldsSeq(words(w.Winery)) {
		if !minor(word) && !slices.Contains(ours, word) {
			return 0, false // le producteur n'est pas celui du nom
		}
	}
	return gap, true
}

func (w apiWine) label() string {
	label := w.Name
	if !contains(words(w.Name), words(w.Winery)) {
		label = w.Winery + " " + label
	}
	if w.Vintage != 0 && !strings.Contains(label, strconv.Itoa(w.Vintage)) {
		label += " " + strconv.Itoa(w.Vintage)
	}
	return label
}

// contains dit si tous les mots de part figurent dans text (voir words).
func contains(text, part string) bool {
	for word := range strings.FieldsSeq(part) {
		if !strings.Contains(" "+text+" ", " "+word+" ") {
			return false
		}
	}
	return true
}

func euros(f float64) string {
	return strings.Replace(strconv.FormatFloat(f, 'f', 2, 64), ".", ",", 1) + " €"
}

func decimal(f float64) string {
	return strings.Replace(strconv.FormatFloat(f, 'f', -1, 64), ".", ",", 1)
}
