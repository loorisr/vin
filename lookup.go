package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
)

// Suggestion préremplit la fiche d'un vin encore inconnu. Ce qui n'a pas pu être
// déduit reste vide.
type Suggestion struct {
	Name        string `json:"name"`
	Color       string `json:"color"`
	Region      string `json:"region"`
	Appellation string `json:"appellation"`
}

// Lookup interroge les bases publiques : Open Food Facts pour reconnaître un
// code-barres, et celles de quote.go pour le prix et la note.
type Lookup struct {
	client        *http.Client
	userAgent     string
	openFoodFacts bool   // false : aucun code-barres n'est envoyé
	wineAPIKey    string // vide : pas de recherche de note
}

// Open Food Facts demande à chaque application de s'identifier, avec un contact.
func newLookup(contact string) *Lookup {
	agent := "ma-cave/1.0"
	if contact != "" {
		agent += " (" + contact + ")"
	}
	return &Lookup{client: &http.Client{Timeout: 5 * time.Second}, userAgent: agent}
}

// getJSON décode la réponse dans out, laissé intact si la ressource n'existe pas.
func (l *Lookup) getJSON(ctx context.Context, url string, out any, header ...string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", l.userAgent)
	for i := 0; i+1 < len(header); i += 2 {
		req.Header.Set(header[i], header[i+1])
	}
	resp, err := l.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
		return json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(out)
	case http.StatusNotFound:
		return nil
	}
	return fmt.Errorf("%s : réponse HTTP %d", req.URL.Host, resp.StatusCode)
}

// La version est fixée en entier : la structure des réponses change d'une
// version mineure à l'autre.
const offAPI = "https://world.openfoodfacts.org/api/v3.6/product/"

const offFields = "product_name,product_name_fr,generic_name_fr,brands,categories_tags"

type offProduct struct {
	Name       string   `json:"product_name"`
	NameFr     string   `json:"product_name_fr"`
	Generic    string   `json:"generic_name_fr"`
	Brands     string   `json:"brands"`
	Categories []string `json:"categories_tags"`
}

// Suggest renvoie nil, nil si le code est inconnu.
func (l *Lookup) Suggest(ctx context.Context, code string) (*Suggestion, error) {
	if !l.knows(code) {
		return nil, nil
	}
	var res struct {
		Product *offProduct `json:"product"` // absent si le code est inconnu
	}
	if err := l.getJSON(ctx, offAPI+code+".json?fields="+offFields, &res); err != nil || res.Product == nil {
		return nil, err
	}
	return res.Product.suggest(), nil
}

// knows dit si le code peut figurer dans les bases d'Open Food Facts. Ceux qui
// commencent par 2 sont internes aux magasins.
func (l *Lookup) knows(code string) bool {
	return l.openFoodFacts && isDigits(code) && len(code) >= 8 && len(code) <= 14 && (len(code) != 13 || code[0] != '2')
}

// suggest renvoie nil si le produit n'a pas de nom. Le millésime n'est jamais
// proposé : un code-barres est réutilisé d'une année à l'autre, et celui
// d'Open Food Facts est celui de la bouteille d'un autre.
func (p *offProduct) suggest() *Suggestion {
	s := &Suggestion{Name: p.name()}
	if s.Name == "" {
		return nil
	}
	s.Color = p.color()
	s.Region, s.Appellation = findRegion(s.Name)
	for i := len(p.Categories) - 1; i >= 0 && s.Region == ""; i-- { // de la plus précise à la plus générale
		_, tag, _ := strings.Cut(p.Categories[i], ":")
		s.Region, s.Appellation = findRegion(strings.Replace(tag, "burgundy", "bourgogne", 1))
	}
	return s
}

// noise est retiré du nom : le millésime et la contenance.
var noise = regexp.MustCompile(`(?i)\bmillésime\b|\b(19|20)\d\d\b|\b\d+([.,]\d+)?\s?(cl|ml|l)\b`)

// name compose « Champagne brut Comte de Senneval », sans répéter une marque
// déjà présente dans le nom.
func (p *offProduct) name() string {
	name := strings.TrimSpace(p.NameFr)
	if name == "" {
		name = strings.TrimSpace(p.Name)
	}
	known := name == ""
	for brand := range strings.SplitSeq(p.Brands, ",") {
		b := words(brand)
		known = known || len(b) < 2 || b == "san marque" || strings.Contains(" "+words(name)+" ", " "+b+" ")
	}
	brand, _, _ := strings.Cut(p.Brands, ",")
	if !known || name == "" {
		name += " " + brand
	}
	name = strings.Join(strings.Fields(noise.ReplaceAllString(name, "")), " ")
	return strings.Trim(name, " -–,")
}

// Une étiquette ou un mot par catégorie ; la bière et les apéritifs d'abord (une
// bière blanche n'est pas un vin blanc), puis les bulles, car un champagne est
// aussi classé blanc ou rosé.
var colorTags = []struct{ color, tags, words string }{
	{"biere", "beers", "biere"},
	{"aperitif", "aperitifs vermouths", "aperitif vermouth"},
	{"effervescent", "sparkling-wines champagnes cremants", "champagne cremant mousseux petillant prosecco cava"},
	{"rose", "rose-wines", "rose"},
	{"rouge", "red-wines", "rouge"},
	{"blanc", "white-wines", "blanc"},
}

func (p *offProduct) color() string {
	for _, c := range colorTags {
		for tag := range strings.FieldsSeq(c.tags) {
			if slices.Contains(p.Categories, "en:"+tag) {
				return c.color
			}
		}
	}
	text := strings.Fields(words(p.NameFr + " " + p.Name + " " + p.Generic))
	for _, c := range colorTags {
		for word := range strings.FieldsSeq(c.words) {
			if slices.Contains(text, word) {
				return c.color
			}
		}
	}
	return ""
}

// appellations range les appellations par région. L'interface lit le même fichier.
var appellations = func() map[string][]string {
	data, err := webFS.ReadFile("web/appellations.json")
	if err != nil {
		panic(err) // fichier embarqué : impossible en pratique
	}
	var m map[string][]string
	if err := json.Unmarshal(data, &m); err != nil {
		panic(err)
	}
	return m
}()

// findRegion cherche l'appellation la plus longue citée dans text : « Blaye
// Côtes de Bordeaux » l'emporte sur « Bordeaux ». À défaut, le nom d'une région
// suffit, et l'appellation reste vide.
func findRegion(text string) (region, appellation string) {
	text = " " + words(text) + " "
	longest := 0
	try := func(r, a, name string) {
		if name = words(name); len(name) > longest && strings.Contains(text, " "+name+" ") {
			region, appellation, longest = r, a, len(name)
		}
	}
	for r, list := range appellations {
		for _, a := range list {
			try(r, a, a)
		}
	}
	if region == "" {
		for r := range appellations {
			try(r, "", r)
		}
	}
	return region, appellation
}

var unaccent = strings.NewReplacer("à", "a", "â", "a", "ä", "a", "ã", "a", "ç", "c", "é", "e", "è", "e", "ê", "e", "ë", "e",
	"í", "i", "î", "i", "ï", "i", "ô", "o", "ö", "o", "ù", "u", "û", "u", "ü", "u", "ÿ", "y", "œ", "oe", "æ", "ae")

// words ramène un texte à des mots comparables : sans accent, majuscule,
// ponctuation ni pluriel, et « St » écrit « saint ».
func words(s string) string {
	list := strings.FieldsFunc(unaccent.Replace(strings.ToLower(s)), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
	for i, w := range list {
		switch w = strings.TrimSuffix(w, "s"); w {
		case "st":
			w = "saint"
		case "ste":
			w = "sainte"
		}
		list[i] = w
	}
	return strings.Join(list, " ")
}
