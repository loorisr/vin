package main

import (
	"context"
	"fmt"
	"log"
	"math"
	"net/url"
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
// WineAPI, par nom et millésime. WineAPI sert aussi de secours pour le prix.
func (l *Lookup) Quote(ctx context.Context, code, name string, vintage int) Quote {
	q := Quote{Notes: []string{}}
	var wg sync.WaitGroup
	var shelf *shelfPrice
	var wine *apiWine
	var errPrice, errWine error
	wg.Go(func() { shelf, errPrice = l.shelfPrice(ctx, code) })
	wg.Go(func() { wine, errWine = l.findWine(ctx, name, vintage) })
	wg.Wait()

	if shelf != nil {
		q.Price = shelf.Price
		q.note("%s relevés en magasin le %s (Open Prices).", euros(shelf.Price), shelf.Date)
	}
	if wine != nil {
		if q.Price == 0 {
			errWine = l.priceRange(ctx, wine, &q)
		}
		if wine.Rating > 0 && wine.Rating <= maxRating {
			q.Rating = math.Round(wine.Rating*10) / 10
			q.note("%s/5 en moyenne sur %d avis pour « %s » (WineAPI).", decimal(q.Rating), wine.Count, wine.label())
		} else if wine.Rating != 0 {
			log.Printf("WineAPI : note %v hors de l'échelle attendue (0 à 5)", wine.Rating)
		}
	}
	if errPrice != nil {
		q.failed("Open Prices", errPrice)
	}
	if errWine != nil {
		q.failed("WineAPI", errWine)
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

/* ---------- WineAPI : notes, et prix quand il y en a ---------- */

const wineAPI = "https://api.wineapi.io/wines/"

type apiWine struct {
	ID      string  `json:"id"`
	Name    string  `json:"name"`
	Winery  string  `json:"winery"`
	Vintage int     `json:"vintage"` // 0 si absent
	Rating  float64 `json:"averageRating"`
	Count   int     `json:"ratingsCount"`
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

// findWine renvoie nil si aucun résultat n'est ce vin, dans ce millésime : la
// note d'un vin voisin ou d'une autre année serait trompeuse.
func (l *Lookup) findWine(ctx context.Context, name string, vintage int) (*apiWine, error) {
	if l.wineAPIKey == "" || words(name) == "" {
		return nil, nil
	}
	var res struct {
		Results []apiWine `json:"results"`
	}
	err := l.getJSON(ctx, wineAPI+"search?limit=50&q="+url.QueryEscape(name), &res, "X-API-Key", l.wineAPIKey)
	if err != nil {
		return nil, err
	}
	var undated *apiWine // à défaut du bon millésime : une fiche commune à toutes les années
	for _, w := range res.Results {
		ours, theirs := words(name), words(noise.ReplaceAllString(w.Winery+" "+w.Name, ""))
		// L'un peut être plus détaillé que l'autre. Sans producteur, « Bordeaux »
		// ne suffit pas à reconnaître « Bordeaux Baron de Lestac ».
		same := contains(theirs, ours) || (w.Winery != "" && contains(ours, theirs))
		switch {
		case !same:
		case vintage == 0 || w.Vintage == vintage:
			return &w, nil
		case w.Vintage == 0 && undated == nil:
			undated = &w
		}
	}
	return undated, nil
}

// priceRange complète q avec le milieu de la fourchette de prix de WineAPI.
func (l *Lookup) priceRange(ctx context.Context, w *apiWine, q *Quote) error {
	var res struct {
		Range *struct {
			Min      float64 `json:"min"`
			Max      float64 `json:"max"`
			Currency string  `json:"currency"`
		} `json:"priceRange"`
	}
	if err := l.getJSON(ctx, wineAPI+url.PathEscape(w.ID), &res, "X-API-Key", l.wineAPIKey); err != nil {
		return err
	}
	if r := res.Range; r != nil && r.Currency == "EUR" && r.Min > 0 && r.Max >= r.Min && r.Max <= maxPrice {
		q.Price = math.Round((r.Min+r.Max)*50) / 100
		q.note("Entre %s et %s pour « %s » (WineAPI).", euros(r.Min), euros(r.Max), w.label())
	}
	return nil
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
