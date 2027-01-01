package main

import (
	"encoding/json"
	"errors"
	"io"
	"log"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	maxQuantity = 100_000
	maxPrice    = 100_000
	maxRating   = 5
	maxComment  = 1000 // caractères, comme dans index.html
	maxAlcohol  = 100
	maxGrapes   = 200     // caractères, comme dans index.html
	maxPhoto    = 2 << 20 // octets ; l'interface réduit les photos bien en dessous
)

// colors, dans le même ordre que COLORS dans format.js. Les deux dernières ne sont
// pas des couleurs de vin, mais se rangent et se comptent de la même façon.
var colors = []string{"rouge", "rose", "blanc", "effervescent", "aperitif", "biere"}

var photoTypes = []string{"image/jpeg", "image/png", "image/webp"}

const errBadQuantity = badRequest("nombre de bouteilles invalide")

// badRequest est une erreur de saisie, dont le message est montré à l'utilisateur.
type badRequest string

func (e badRequest) Error() string { return string(e) }

type API struct {
	store  *Store
	lookup *Lookup
}

func (a *API) routes(mux *http.ServeMux) {
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		if err := a.store.db.PingContext(r.Context()); err != nil {
			http.Error(w, "base indisponible", http.StatusServiceUnavailable)
			return
		}
		io.WriteString(w, "ok")
	})
	handle := func(pattern string, h func(*http.Request) (any, error)) {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			v, err := h(r)
			if err != nil {
				writeError(w, r, err)
				return
			}
			writeJSON(w, http.StatusOK, v)
		})
	}
	handle("GET /api/wines", a.list)
	handle("POST /api/wines", a.create)
	handle("PATCH /api/wines/{id}", a.update)
	handle("DELETE /api/wines/{id}", a.delete)
	handle("PUT /api/wines/{id}/photo", a.setPhoto)
	handle("DELETE /api/wines/{id}/photo", a.deletePhoto)
	mux.HandleFunc("GET /api/wines/{id}/photo", a.photo)
	handle("POST /api/wines/{id}/movements", a.move)
	handle("DELETE /api/wines/{id}/movements/{movement}", a.undo)
	handle("GET /api/barcodes/{code}", a.barcode)
	handle("GET /api/quote", a.quote)
	handle("GET /api/stats", a.stats)
}

func (a *API) list(r *http.Request) (any, error) { return a.store.List(r.Context()) }

func (a *API) create(r *http.Request) (any, error) {
	var patch WinePatch
	if err := readJSON(r, &patch); err != nil {
		return nil, err
	}
	if patch.Name == nil {
		return nil, badRequest("le nom est obligatoire")
	}
	if patch.Color == nil {
		return nil, badRequest("la catégorie est obligatoire")
	}
	if err := patch.normalize(); err != nil {
		return nil, err
	}
	var w Wine
	patch.apply(&w)
	return a.store.Create(r.Context(), w)
}

func (a *API) update(r *http.Request) (any, error) {
	id, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	var patch WinePatch
	if err := readJSON(r, &patch); err != nil {
		return nil, err
	}
	if err := patch.normalize(); err != nil {
		return nil, err
	}
	return a.store.Update(r.Context(), id, patch)
}

func (a *API) delete(r *http.Request) (any, error) {
	id, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	return struct{}{}, a.store.Delete(r.Context(), id)
}

// setPhoto reçoit l'image telle quelle dans le corps de la requête.
func (a *API) setPhoto(r *http.Request) (any, error) {
	id, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	data, err := io.ReadAll(http.MaxBytesReader(nil, r.Body, maxPhoto))
	if tooBig := (*http.MaxBytesError)(nil); errors.As(err, &tooBig) {
		return nil, badRequest("photo trop lourde (2 Mo maximum)")
	}
	if err != nil {
		return nil, badRequest("photo reçue incomplète")
	}
	if !slices.Contains(photoTypes, http.DetectContentType(data)) {
		return nil, badRequest("format de photo inconnu (JPEG, PNG ou WebP)")
	}
	return a.store.SetPhoto(r.Context(), id, data)
}

func (a *API) deletePhoto(r *http.Request) (any, error) {
	id, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	return a.store.SetPhoto(r.Context(), id, nil)
}

// photo envoie l'image. Son adresse contient sa version (voir Wine.Photo) : elle
// peut rester en cache.
func (a *API) photo(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		writeError(w, r, err)
		return
	}
	data, err := a.store.Photo(r.Context(), id)
	if err != nil {
		writeError(w, r, err)
		return
	}
	w.Header().Set("Content-Type", http.DetectContentType(data))
	w.Header().Set("Cache-Control", "private, max-age=31536000, immutable")
	w.Write(data)
}

func (a *API) move(r *http.Request) (any, error) {
	id, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	var in struct {
		Delta int `json:"delta"`
	}
	if err := readJSON(r, &in); err != nil {
		return nil, err
	}
	if in.Delta == 0 || in.Delta < -maxQuantity || in.Delta > maxQuantity {
		return nil, errBadQuantity
	}
	w, movement, err := a.store.Move(r.Context(), id, in.Delta)
	return struct {
		Wine     Wine  `json:"wine"`
		Movement int64 `json:"movement"`
	}{w, movement}, err
}

func (a *API) undo(r *http.Request) (any, error) {
	id, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	movement, err := pathID(r, "movement")
	if err != nil {
		return nil, err
	}
	return a.store.Undo(r.Context(), id, movement)
}

// barcode dit à quels vins correspond un code scanné ou, s'il est inconnu, ce
// qu'Open Food Facts propose pour préremplir la fiche.
func (a *API) barcode(r *http.Request) (any, error) {
	code, err := normalizeBarcode(r.PathValue("code"))
	if err != nil {
		return nil, err
	}
	if code == "" {
		return nil, badRequest("code-barres vide")
	}
	wines, err := a.store.ByBarcode(r.Context(), code)
	if err != nil {
		return nil, err
	}
	out := struct {
		Barcode    string      `json:"barcode"`
		Wines      []Wine      `json:"wines"`
		Suggestion *Suggestion `json:"suggestion"`
	}{Barcode: code, Wines: wines}
	if len(wines) == 0 {
		// Une panne d'Open Food Facts ne doit pas empêcher la saisie à la main.
		if out.Suggestion, err = a.lookup.Suggest(r.Context(), code); err != nil {
			log.Printf("recherche de %s : %v", code, err)
		}
	}
	return out, nil
}

// quote cherche le prix et la note d'un vin dont la fiche est en cours de saisie.
func (a *API) quote(r *http.Request) (any, error) {
	code, err := normalizeBarcode(r.FormValue("barcode"))
	if err != nil {
		return nil, err
	}
	vintage, _ := strconv.Atoi(r.FormValue("vintage")) // 0 : sans millésime
	return a.lookup.Quote(r.Context(), code, Wine{Name: r.FormValue("name"), Color: r.FormValue("color"), Vintage: vintage}), nil
}

func (a *API) stats(r *http.Request) (any, error) {
	return a.store.Stats(r.Context(), time.Now().AddDate(-1, 0, 0))
}

// normalize nettoie et valide les champs présents.
func (patch *WinePatch) normalize() error {
	for _, f := range []struct {
		text  *string
		max   int
		error string
	}{
		{patch.Name, 200, "nom trop long (200 caractères maximum)"},
		{patch.Region, 60, "région trop longue (60 caractères maximum)"},
		{patch.Appellation, 100, "appellation trop longue (100 caractères maximum)"},
	} {
		if f.text == nil {
			continue
		}
		*f.text = strings.Join(strings.Fields(*f.text), " ")
		if utf8.RuneCountInString(*f.text) > f.max {
			return badRequest(f.error)
		}
	}
	if patch.Grapes != nil {
		*patch.Grapes = normalizeGrapes(*patch.Grapes)
		if utf8.RuneCountInString(*patch.Grapes) > maxGrapes {
			return badRequest("trop de cépages (200 caractères maximum)")
		}
	}
	if patch.Name != nil && *patch.Name == "" {
		return badRequest("le nom est obligatoire")
	}
	if patch.Color != nil && !slices.Contains(colors, *patch.Color) {
		return badRequest("catégorie inconnue")
	}
	if v := patch.Vintage; v != nil && *v != 0 && (*v < 1800 || *v > time.Now().Year()+1) {
		return badRequest("millésime invalide")
	}
	if q := patch.Quantity; q != nil && (*q < 0 || *q > maxQuantity) {
		return errBadQuantity
	}
	if p := patch.Price; p != nil {
		if *p = math.Round(*p*100) / 100; *p < 0 || *p > maxPrice {
			return badRequest("prix invalide")
		}
	}
	if n := patch.Rating; n != nil {
		if *n = math.Round(*n*10) / 10; *n < 0 || *n > maxRating {
			return badRequest("la note va de 0 à 5")
		}
	}
	if d := patch.Alcohol; d != nil {
		if *d = math.Round(*d*10) / 10; *d < 0 || *d > maxAlcohol {
			return badRequest("degré d'alcool invalide")
		}
	}
	if o := patch.Opinion; o != nil && (*o < -1 || *o > 1) {
		return badRequest("avis invalide")
	}
	if c := patch.Comment; c != nil { // les retours à la ligne sont gardés
		if *c = strings.TrimSpace(*c); utf8.RuneCountInString(*c) > maxComment {
			return badRequest("commentaire trop long (1000 caractères maximum)")
		}
	}
	if patch.Barcode != nil {
		code, err := normalizeBarcode(*patch.Barcode)
		if err != nil {
			return err
		}
		patch.Barcode = &code
	}
	return nil
}

// normalizeGrapes écrit « merlot,  cabernet franc » comme « Merlot, Cabernet
// franc », sans doublon : chaque cépage n'a ainsi qu'une ligne dans les statistiques.
func normalizeGrapes(s string) string {
	var list, seen []string
	for grape := range strings.SplitSeq(s, ",") {
		grape = strings.Join(strings.Fields(grape), " ")
		if key := words(grape); key != "" && !slices.Contains(seen, key) {
			seen = append(seen, key)
			first, size := utf8.DecodeRuneInString(grape)
			list = append(list, string(unicode.ToUpper(first))+strings.ToLower(grape[size:]))
		}
	}
	return strings.Join(list, ", ")
}

// normalizeBarcode supprime les espaces et ramène un UPC-A (12 chiffres) à son
// équivalent EAN-13, pour qu'un même vin ne soit pas créé deux fois.
func normalizeBarcode(s string) (string, error) {
	s = strings.Join(strings.Fields(s), "")
	if len(s) > 64 {
		return "", badRequest("code-barres trop long")
	}
	for _, c := range s {
		if c < '!' || c > '~' {
			return "", badRequest("code-barres invalide")
		}
	}
	if len(s) == 12 && isDigits(s) {
		s = "0" + s
	}
	return s, nil
}

func isDigits(s string) bool { return strings.Trim(s, "0123456789") == "" }

func pathID(r *http.Request, name string) (int64, error) {
	id, err := strconv.ParseInt(r.PathValue(name), 10, 64)
	if err != nil {
		return 0, errNotFound
	}
	return id, nil
}

func readJSON(r *http.Request, v any) error {
	dec := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 64<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return badRequest("requête invalide")
	}
	return nil
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, r *http.Request, err error) {
	var bad badRequest
	status, msg := http.StatusInternalServerError, "erreur interne du serveur"
	switch {
	case errors.As(err, &bad):
		status, msg = http.StatusBadRequest, err.Error()
	case errors.Is(err, errNotFound):
		status, msg = http.StatusNotFound, errNotFound.Error()
	case errors.Is(err, errInsufficient), errors.Is(err, errDuplicate), errors.Is(err, errNotLast):
		status, msg = http.StatusConflict, err.Error()
	default:
		log.Printf("%s %s : %v", r.Method, r.URL.Path, err)
	}
	writeJSON(w, status, map[string]string{"error": msg})
}
