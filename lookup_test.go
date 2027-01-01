package main

import (
	"context"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// Produits relevés tels quels dans Open Food Facts.
func TestSuggest(t *testing.T) {
	for _, tt := range []struct {
		product offProduct
		want    Suggestion
	}{
		{offProduct{NameFr: "Bordeaux 2013", Brands: "Baron de Lestac", Categories: []string{"en:wines", "en:red-wines", "en:bordeaux-wines"}},
			Suggestion{"Bordeaux Baron de Lestac", "rouge", "Bordeaux", "Bordeaux"}},
		{offProduct{NameFr: "Vin rouge AOC Bordeaux Supérieur Chevalier de Landerac 75cl", Brands: "U", Categories: []string{"en:red-wines"}},
			Suggestion{"Vin rouge AOC Bordeaux Supérieur Chevalier de Landerac", "rouge", "Bordeaux", "Bordeaux Supérieur"}},
		{offProduct{NameFr: "Blaye Côtes de Bordeaux AOP rouge Chevalier de Landérac", Brands: "U"},
			Suggestion{"Blaye Côtes de Bordeaux AOP rouge Chevalier de Landérac", "rouge", "Bordeaux", "Blaye Côtes de Bordeaux"}},
		{offProduct{Name: "Champagne brut", Brands: "Comte de Senneval", Categories: []string{"en:wines", "en:sparkling-wines", "en:champagnes"}},
			Suggestion{"Champagne brut Comte de Senneval", "effervescent", "Champagne", "Champagne"}},
		{offProduct{NameFr: "Muscadet 2016", Brands: "Sans marque", Categories: []string{"en:white-wines", "fr:muscadet-sevre-et-maine"}},
			Suggestion{"Muscadet", "blanc", "Loire", "Muscadet"}},
		{offProduct{NameFr: "Vin rosé", Brands: "Rosé à la Rose", Categories: []string{"en:wines", "en:rose-wines", "fr:cotes-de-provence"}},
			Suggestion{"Vin rosé Rosé à la Rose", "rose", "Provence", "Côtes de Provence"}},
		{offProduct{NameFr: "Valestrel Côtes de Provence millésime 2020", Brands: "Valestrel", Generic: "Vin rosé"},
			Suggestion{"Valestrel Côtes de Provence", "rose", "Provence", "Côtes de Provence"}},
		{offProduct{NameFr: "Vin", Categories: []string{"en:wines", "en:burgundy-wines"}},
			Suggestion{"Vin", "", "Bourgogne", "Bourgogne"}},
		{offProduct{NameFr: "Bière blanche", Brands: "Hoegaarden", Categories: []string{"en:beers", "en:wheat-beers"}},
			Suggestion{"Bière blanche Hoegaarden", "biere", "", ""}},
		{offProduct{NameFr: "Vermouth blanc", Brands: "Martini"},
			Suggestion{"Vermouth blanc Martini", "aperitif", "", ""}},
	} {
		if got := tt.product.suggest(); got == nil || *got != tt.want {
			t.Errorf("%s\n  obtenu  %+v\n  attendu %+v", tt.product.NameFr+tt.product.Name, got, tt.want)
		}
	}
	if got := (&offProduct{}).suggest(); got != nil {
		t.Errorf("produit sans nom : %+v", got)
	}
}

func TestFindRegion(t *testing.T) {
	for text, want := range map[string][2]string{
		"Château X, St-Émilion grand cru": {"Bordeaux", "Saint-Émilion Grand Cru"},
		"CHATEAUNEUF DU PAPE":             {"Rhône", "Châteauneuf-du-Pape"},
		"Hautes Côtes de Beaune":          {"Bourgogne", "Hautes-Côtes de Beaune"},
		"Crémant d'Alsace brut":           {"Alsace", "Crémant d’Alsace"},
		"Muscat de Beaumes de Venise":     {"Rhône", "Muscat de Beaumes-de-Venise"},
		"Rouge du Jura":                   {"Jura", ""},
		"Vin de France":                   {"", ""},
		"Margauxette":                     {"", ""},
	} {
		if r, a := findRegion(text); r != want[0] || a != want[1] {
			t.Errorf("%s : %q %q, attendu %q", text, r, a, want)
		}
	}
	// Une appellation présente deux fois donnerait une région au hasard.
	seen := map[string]string{}
	for region, list := range appellations {
		for _, name := range list {
			if other, ok := seen[words(name)]; ok {
				t.Errorf("%s figure dans %s et %s", name, other, region)
			}
			seen[words(name)] = region
		}
	}
}

// fakeLookup répond à chaque adresse contenant une clé de replies ; toute autre
// requête fait échouer le test. Une réponse « 503 » simule une panne.
func fakeLookup(t *testing.T, replies map[string]string) *Lookup {
	l := newLookup("moi@example.com")
	l.openFoodFacts = true
	l.client.Transport = transport(func(r *http.Request) (*http.Response, error) {
		if got := r.Header.Get("User-Agent"); got != "ma-cave/1.0 (moi@example.com)" {
			t.Errorf("User-Agent : %s", got)
		}
		if key := r.Header.Get("X-API-Key"); (r.URL.Host == "api.wineapi.io") != (key == "secret") {
			t.Errorf("clé %q envoyée à %s", key, r.URL.Host)
		}
		for part, body := range replies {
			if !strings.Contains(r.URL.String(), part) {
				continue
			}
			status := 200
			if n, err := strconv.Atoi(body); err == nil {
				status = n
			}
			return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
		}
		t.Errorf("requête inattendue : %s", r.URL)
		return nil, io.ErrUnexpectedEOF
	})
	return l
}

type transport func(*http.Request) (*http.Response, error)

func (f transport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestSuggestByCode(t *testing.T) {
	for body, want := range map[string]string{
		`{"product":{"product_name":"Chablis","categories_tags":["en:white-wines"]}}`: "Bourgogne",
		`{"status":"failure"}`: "",
		"404":                  "",
	} {
		s, err := fakeLookup(t, map[string]string{"/3256220817646.json": body}).Suggest(context.Background(), "3256220817646")
		if err != nil || (s == nil) != (want == "") || (s != nil && s.Region != want) {
			t.Errorf("%s : %+v, %v", body, s, err)
		}
	}
	if _, err := fakeLookup(t, map[string]string{"/3256220817646.json": "503"}).Suggest(context.Background(), "3256220817646"); err == nil {
		t.Error("une panne doit être signalée")
	}
	l := fakeLookup(t, nil) // aucune requête attendue
	for _, code := range []string{"", "ABC12345", "123", "2000000000001"} {
		if s, err := l.Suggest(context.Background(), code); s != nil || err != nil {
			t.Errorf("%s : %+v, %v", code, s, err)
		}
	}
	l.openFoodFacts = false
	if s, err := l.Suggest(context.Background(), "3256220817646"); s != nil || err != nil {
		t.Errorf("désactivé : %+v, %v", s, err)
	}
}

const prices = `{"items":[
	{"price":3.5,"currency":"EUR","price_is_discounted":true,"price_without_discount":null,"date":"2026-12-24"},
	{"price":3.9,"currency":"EUR","price_is_discounted":true,"price_without_discount":4.4,"date":"2026-11-02"},
	{"price":5,"currency":"EUR","price_is_discounted":false,"price_without_discount":null,"date":"2025-01-01"}]}`

// Réponses relevées dans WineAPI. averageRating manque quand il n'y a pas d'avis.
const search = `{"results":[
	{"name":"Château Margaux","vintage":2015,"type":"red","winery":"Château Margaux","region":"Margaux","ratingsCount":0},
	{"name":"Pavillon Rouge du Château Margaux","vintage":null,"type":"red","winery":"Château Margaux","region":"Margaux","averageRating":4.5,"ratingsCount":2219},
	{"name":"Margaux du Château Margaux","vintage":null,"type":"red","winery":"Château Margaux","region":"Margaux","averageRating":4.43,"ratingsCount":996},
	{"name":"Margaux","vintage":null,"type":"red","winery":"Château Larruau","region":"Margaux","averageRating":4.11,"ratingsCount":311},
	{"name":"Bordeaux Rouge","vintage":null,"type":"red","winery":"Baron Philippe de Rothschild","region":"Médoc","averageRating":3.29,"ratingsCount":1455},
	{"name":"Baron de Lestac, Bordeaux","vintage":null,"type":"red","winery":"Baron de Lestac","region":"Bordeaux","averageRating":3.53,"ratingsCount":3585},
	{"name":"Brut Rosé Champagne","vintage":null,"type":"sparkling","winery":"Comte de Senneval","region":"Champagne","averageRating":3.58,"ratingsCount":32},
	{"name":"Brut Champagne","vintage":null,"type":"sparkling","winery":"Comte de Senneval","region":"Champagne","averageRating":3.49,"ratingsCount":587},
	{"name":"Demi-Sec Champagne","vintage":null,"type":"sparkling","winery":"Comte de Senneval","region":"Champagne","averageRating":3.45,"ratingsCount":38},
	{"name":"Brut Champagne","vintage":null,"type":"sparkling","winery":"Comtesse Lafond","region":"Champagne","averageRating":3.99,"ratingsCount":60},
	{"name":"Côtes du Rhône","vintage":null,"type":"red","winery":"Grand Nicolet","region":"Southern Rhône","averageRating":3.84,"ratingsCount":125},
	{"name":"Connétable Talbot Saint-Julien","vintage":null,"type":"red","winery":"Château Talbot","region":"Saint-Julien","averageRating":3.97,"ratingsCount":1681},
	{"name":"Saint-Julien (Grand Cru Classé)","vintage":null,"type":"red","winery":"Château Talbot","region":"Saint-Julien","averageRating":4.3,"ratingsCount":5737},
	{"name":"Chablis Grand Cru","vintage":null,"type":"white","winery":"William Fèvre","region":"Chablis","averageRating":4.3,"ratingsCount":10},
	{"name":"Rosé","vintage":2016,"type":"rosé","winery":"La Vieille Ferme","region":"Vin de France","averageRating":3.61,"ratingsCount":3643},
	{"name":"Le Roc des Mates Pic Saint Loup","vintage":null,"type":"red","winery":"Château de Cazeneuve","region":"Pic-Saint-Loup","averageRating":4.09,"ratingsCount":213},
	{"name":"Le Roc des Mates Pic Saint Loup","vintage":2019,"type":"red","winery":"Château de Cazeneuve","region":"Pic-Saint-Loup","averageRating":4.2,"ratingsCount":12}]}`

func TestRating(t *testing.T) {
	l := fakeLookup(t, map[string]string{"/wines/search": search})
	l.wineAPIKey = "secret"
	for _, tt := range []struct {
		wine   Wine
		rating float64
	}{
		{Wine{Name: "Bordeaux Baron de Lestac", Color: "rouge", Vintage: 2019}, 3.5},
		{Wine{Name: "Baron de Lestac 2019"}, 3.5},
		{Wine{Name: "Bordeaux Baron de Lestac", Color: "blanc"}, 0},
		{Wine{Name: "Champagne brut Comte de Senneval", Color: "effervescent"}, 3.5},
		{Wine{Name: "Champagne brut rosé Comte de Senneval", Color: "effervescent"}, 3.6},
		{Wine{Name: "Château Margaux", Color: "rouge", Vintage: 2015}, 0}, // ni le second vin, ni le troisième
		{Wine{Name: "Pavillon Rouge du Château Margaux", Color: "rouge"}, 4.5},
		{Wine{Name: "Côtes du Rhône Guigal", Color: "rouge"}, 0},
		{Wine{Name: "Côtes du Rhône", Color: "rouge"}, 0}, // producteur inconnu
		{Wine{Name: "Château de Cazeneuve Le Roc des Mates", Color: "rouge", Vintage: 2019}, 4.2},
		{Wine{Name: "Château de Cazeneuve Le Roc des Mates", Color: "rouge", Vintage: 2018}, 4.1},
		{Wine{Name: "Château Talbot", Color: "rouge", Vintage: 2016}, 4.3},
		{Wine{Name: "Château Talbot grand cru classé", Color: "rouge"}, 4.3},
		{Wine{Name: "Chablis William Fèvre", Color: "blanc"}, 0},          // pas le grand cru
		{Wine{Name: "La Vieille Ferme", Color: "rose", Vintage: 2023}, 0}, // note d'une autre année
		{Wine{Name: "La Vieille Ferme rosé", Color: "rose", Vintage: 2016}, 3.6},
		{Wine{Name: ""}, 0},
	} {
		if q := l.Quote(context.Background(), "", tt.wine); q.Rating != tt.rating {
			t.Errorf("%+v\n  obtenu %+v", tt, q)
		}
	}
}

func TestQuote(t *testing.T) {
	ctx := context.Background()
	lestac := Wine{Name: "Bordeaux Baron de Lestac", Color: "rouge", Vintage: 2019}
	l := fakeLookup(t, map[string]string{"product_code=3211203433220": prices, "/wines/search": search})
	l.wineAPIKey = "secret"
	got := l.Quote(ctx, "3211203433220", lestac)
	want := Quote{4.4, 3.5, []string{"4,40 € relevés en magasin le 02/11/2026 (Open Prices).", // hors promotion
		"3,5/5 en moyenne sur 3585 avis, tous millésimes confondus, pour « Baron de Lestac, Bordeaux » (WineAPI)."}}
	if got.Price != want.Price || got.Rating != want.Rating || !slices.Equal(got.Notes, want.Notes) {
		t.Errorf("obtenu %+v", got)
	}

	// Une source en panne n'empêche pas l'autre de répondre.
	l = fakeLookup(t, map[string]string{"product_code=": prices, "/wines/search": "429"})
	l.wineAPIKey = "secret"
	if q := l.Quote(ctx, "3211203433220", lestac); q.Price != 4.4 || len(q.Notes) != 2 || !strings.Contains(q.Notes[1], "WineAPI n’a pas répondu") {
		t.Errorf("%+v", q)
	}
	// Sans clé, WineAPI n'est pas appelé.
	l = fakeLookup(t, map[string]string{"product_code=": `{"items":[]}`})
	if q := l.Quote(ctx, "3211203433220", lestac); q.Price != 0 || q.Rating != 0 || len(q.Notes) != 1 {
		t.Errorf("%+v", q)
	}
}

// Un scan inconnu reste utilisable quand Open Food Facts est en panne.
func TestBarcodeLookupFailure(t *testing.T) {
	a := newApp(t)
	a.api.lookup = fakeLookup(t, map[string]string{"": "503"})
	var found struct {
		Barcode    string
		Wines      []Wine
		Suggestion *Suggestion
	}
	a.call("GET", "/api/barcodes/3256220817646", nil, 200, &found)
	if found.Barcode != "3256220817646" || found.Wines == nil || found.Suggestion != nil {
		t.Errorf("%+v", found)
	}
	var q Quote
	a.call("GET", "/api/quote?barcode=3256220817646&name=Chablis&vintage=", nil, 200, &q)
	if q.Price != 0 || len(q.Notes) == 0 {
		t.Errorf("%+v", q)
	}
}
