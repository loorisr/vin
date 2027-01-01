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

const (
	prices = `{"items":[
		{"price":3.5,"currency":"EUR","price_is_discounted":true,"price_without_discount":null,"date":"2026-12-24"},
		{"price":3.9,"currency":"EUR","price_is_discounted":true,"price_without_discount":4.4,"date":"2026-11-02"},
		{"price":5,"currency":"EUR","price_is_discounted":false,"price_without_discount":null,"date":"2025-01-01"}]}`
	search = `{"results":[
		{"id":"a","name":"Bordeaux","vintage":2019,"winery":null,"averageRating":1,"ratingsCount":9},
		{"id":"b","name":"Bordeaux Rouge","vintage":2018,"winery":"Baron de Lestac","averageRating":3.2,"ratingsCount":80},
		{"id":"c","name":"Bordeaux Rouge","vintage":null,"winery":"Baron de Lestac","averageRating":3.44,"ratingsCount":900},
		{"id":"d","name":"Bordeaux Rouge","vintage":2019,"winery":"Baron de Lestac","averageRating":3.66,"ratingsCount":120}]}`
)

func TestQuote(t *testing.T) {
	ctx := context.Background()
	const code, name = "3211203433220", "Bordeaux Baron de Lestac"
	l := fakeLookup(t, map[string]string{"product_code=" + code: prices, "/wines/search": search,
		"/wines/b": `{"priceRange":{"min":6,"max":9.5,"currency":"EUR"}}`, "/wines/c": `{"priceRange":{"min":6,"max":9,"currency":"USD"}}`,
		"/wines/d": `{"priceRange":null}`})
	l.wineAPIKey = "secret"
	for _, tt := range []struct {
		code, name    string
		vintage       int
		price, rating float64
	}{
		{code, name, 2019, 4.4, 3.7}, // prix hors promotion, note du bon millésime
		{code, name, 2015, 4.4, 3.4}, // à défaut, la fiche sans millésime
		{"", name, 2018, 7.75, 3.2},  // prix de WineAPI
		{"", name, 2015, 0, 3.4},     // prix en dollars ignoré
		{"", name, 2019, 0, 3.7},
		{code, "Bordeaux Chevalier de Landerac", 2019, 4.4, 0}, // un autre vin
		{code, "", 2019, 4.4, 0},
	} {
		q := l.Quote(ctx, tt.code, tt.name, tt.vintage)
		if q.Price != tt.price || q.Rating != tt.rating {
			t.Errorf("%+v\n  obtenu %+v", tt, q)
		}
	}
	want := []string{"4,40 € relevés en magasin le 02/11/2026 (Open Prices).",
		"3,7/5 en moyenne sur 120 avis pour « Baron de Lestac Bordeaux Rouge 2019 » (WineAPI)."}
	if got := l.Quote(ctx, code, name, 2019).Notes; !slices.Equal(got, want) {
		t.Errorf("origine : %q", got)
	}
}

func TestQuoteFailures(t *testing.T) {
	ctx := context.Background()
	// Une source en panne n'empêche pas l'autre de répondre.
	l := fakeLookup(t, map[string]string{"product_code=": prices, "/wines/search": "429"})
	l.wineAPIKey = "secret"
	if q := l.Quote(ctx, "3211203433220", "Chinon", 0); q.Price != 4.4 || len(q.Notes) != 2 || !strings.Contains(q.Notes[1], "WineAPI n’a pas répondu") {
		t.Errorf("%+v", q)
	}
	// Une note sur 100 ne doit pas passer pour une note sur 5.
	l = fakeLookup(t, map[string]string{"/wines/search": `{"results":[{"id":"a","name":"Chinon","averageRating":91}]}`, "/wines/a": "404"})
	l.wineAPIKey = "secret"
	if q := l.Quote(ctx, "", "Chinon", 0); q.Rating != 0 {
		t.Errorf("%+v", q)
	}
	// Sans clé, WineAPI n'est pas appelé.
	l = fakeLookup(t, map[string]string{"product_code=": `{"items":[]}`})
	if q := l.Quote(ctx, "3211203433220", "Chinon", 0); q.Price != 0 || q.Rating != 0 || len(q.Notes) != 1 {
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
