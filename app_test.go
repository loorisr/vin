package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

type app struct {
	t   *testing.T
	url string
	api *API
}

func newApp(t *testing.T) *app {
	t.Helper()
	store, err := openStore(filepath.Join(t.TempDir(), "cave.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	api := &API{store: store, lookup: newLookup("")}
	srv := httptest.NewServer(newHandler(api))
	t.Cleanup(srv.Close)
	return &app{t, srv.URL, api}
}

// call envoie body en JSON, vérifie le statut et décode la réponse dans out.
func (a *app) call(method, path string, body any, wantStatus int, out any) {
	a.t.Helper()
	raw, _ := json.Marshal(body)
	req, _ := http.NewRequest(method, a.url+path, bytes.NewReader(raw))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		a.t.Fatal(err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != wantStatus {
		a.t.Fatalf("%s %s : statut %d, attendu %d (%s)", method, path, resp.StatusCode, wantStatus, data)
	}
	if out != nil {
		if err := json.Unmarshal(data, out); err != nil {
			a.t.Fatalf("%s %s : %v (%s)", method, path, err, data)
		}
	}
}

type obj = map[string]any

func (a *app) create(body obj) Wine {
	a.t.Helper()
	var w Wine
	a.call("POST", "/api/wines", body, 200, &w)
	return w
}

type moved struct {
	Wine     Wine
	Movement int64
}

func (a *app) move(w Wine, delta, wantStatus int) moved {
	a.t.Helper()
	var out moved
	a.call("POST", fmt.Sprintf("/api/wines/%d/movements", w.ID), obj{"delta": delta}, wantStatus, &out)
	return out
}

func TestMovements(t *testing.T) {
	a := newApp(t)
	w := a.create(obj{"name": "  Château   Margaux ", "color": "rouge", "vintage": 2015, "quantity": 2})
	if w.Name != "Château Margaux" || w.Vintage != 2015 || w.Quantity != 2 {
		t.Fatalf("vin inattendu : %+v", w)
	}
	in := a.move(w, 6, 200)
	out := a.move(w, -8, 200)
	if in.Wine.Quantity != 8 || out.Wine.Quantity != 0 {
		t.Errorf("après entrée %d, après sortie %d", in.Wine.Quantity, out.Wine.Quantity)
	}
	a.move(w, -1, 409) // plus que le stock
	a.move(w, 0, 400)
	a.move(w, maxQuantity+1, 400)
	a.move(Wine{ID: 999}, 1, 404)

	undo := func(movement int64, wantStatus int) (w2 Wine) {
		a.call("DELETE", fmt.Sprintf("/api/wines/%d/movements/%d", w.ID, movement), nil, wantStatus, &w2)
		return w2
	}
	undo(in.Movement, 409) // pas le dernier
	if got := undo(out.Movement, 200); got.Quantity != 8 {
		t.Errorf("après annulation : %d", got.Quantity)
	}
	undo(out.Movement, 409) // déjà annulé
	// L'identifiant annulé n'est pas réattribué, sinon une annulation en retard
	// effacerait un autre mouvement.
	if again := a.move(w, -1, 200); again.Movement == out.Movement {
		t.Error("identifiant de mouvement réutilisé")
	}
}

func TestConcurrentMovements(t *testing.T) {
	a := newApp(t)
	w := a.create(obj{"name": "Chinon", "color": "rouge"})
	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() { a.api.store.Move(context.Background(), w.ID, 1) })
	}
	wg.Wait()
	var list []Wine
	a.call("GET", "/api/wines", nil, 200, &list)
	if list[0].Quantity != 20 {
		t.Errorf("%d bouteilles, attendu 20", list[0].Quantity)
	}
}

func TestValidation(t *testing.T) {
	a := newApp(t)
	for _, bad := range []obj{
		{"color": "rouge"},
		{"name": " ", "color": "rouge"},
		{"name": "Chinon"},
		{"name": "Chinon", "color": "vert"},
		{"name": "Chinon", "color": "rouge", "vintage": 19},
		{"name": "Chinon", "color": "rouge", "vintage": time.Now().Year() + 2},
		{"name": "Chinon", "color": "rouge", "quantity": -1},
		{"name": "Chinon", "color": "rouge", "quantity": 1.5},
		{"name": "Chinon", "color": "rouge", "region": strings.Repeat("x", 61)},
		{"name": "Chinon", "color": "rouge", "barcode": "été"},
		{"name": "Chinon", "color": "rouge", "price": -1},
		{"name": "Chinon", "color": "rouge", "rating": 5.1},
		{"name": "Chinon", "color": "rouge", "opinion": 2},
		{"name": "Chinon", "color": "rouge", "alcohol": 101},
		{"name": "Chinon", "color": "rouge", "photo": 1},
		{"name": "Chinon", "color": "rouge", "grapes": strings.Repeat("x", 201)},
		{"name": "Chinon", "color": "rouge", "comment": strings.Repeat("é", 1001)},
		{"name": "Chinon", "color": "rouge", "inconnu": 1},
	} {
		a.call("POST", "/api/wines", bad, 400, nil)
	}
	for _, color := range colors {
		a.create(obj{"name": "x", "color": color})
	}
	w := a.create(obj{"name": "Chinon", "color": "rouge", "quantity": 3})
	path := fmt.Sprintf("/api/wines/%d", w.ID)
	a.call("PATCH", path, obj{"region": "Loire", "vintage": 2020, "price": 8.5, "rating": 3.84}, 200, &w)
	if w.Name != "Chinon" || w.Region != "Loire" || w.Vintage != 2020 || w.Quantity != 3 || w.Price != 8.5 || w.Rating != 3.8 {
		t.Errorf("modification : %+v", w)
	}
	a.call("DELETE", path, nil, 200, nil)
	a.call("DELETE", path, nil, 404, nil)
	a.call("PATCH", path, obj{"name": "x"}, 404, nil)
}

func TestOpinionAndComment(t *testing.T) {
	a := newApp(t)
	w := a.create(obj{"name": "Chinon", "color": "rouge", "opinion": 1, "comment": " Offert par Paul\npour Noël  "})
	if w.Opinion != 1 || w.Comment != "Offert par Paul\npour Noël" {
		t.Errorf("création : %+v", w)
	}
	path := fmt.Sprintf("/api/wines/%d", w.ID)
	a.call("PATCH", path, obj{"opinion": -1}, 200, &w)
	if w.Opinion != -1 || w.Comment != "Offert par Paul\npour Noël" {
		t.Errorf("modification de l'avis : %+v", w)
	}
	a.call("PATCH", path, obj{"opinion": 0, "comment": ""}, 200, &w)
	if w.Opinion != 0 || w.Comment != "" {
		t.Errorf("effacement : %+v", w)
	}
}

func TestAlcoholAndPhoto(t *testing.T) {
	a := newApp(t)
	w := a.create(obj{"name": "Chinon", "color": "rouge", "alcohol": 12.54})
	if w.Alcohol != 12.5 || w.Photo != 0 {
		t.Errorf("création : %+v", w)
	}
	path := fmt.Sprintf("/api/wines/%d", w.ID)
	send := func(path string, data []byte, wantStatus int) (w Wine) {
		t.Helper()
		req, _ := http.NewRequest("PUT", a.url+path+"/photo", bytes.NewReader(data))
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != wantStatus {
			t.Fatalf("envoi de la photo : statut %d, attendu %d", resp.StatusCode, wantStatus)
		}
		json.NewDecoder(resp.Body).Decode(&w)
		return w
	}
	jpeg := []byte("\xff\xd8\xff\xe0 une photo")
	a.call("GET", path+"/photo", nil, 404, nil)
	send(path, []byte("<svg onload=alert(1)>"), 400)
	send(path, nil, 400)
	send(path, append(jpeg, make([]byte, maxPhoto)...), 400)
	send("/api/wines/999", jpeg, 404)

	first := send(path, jpeg, 200)
	second := send(path, append(jpeg, '2'), 200)
	if first.Photo == 0 || second.Photo <= first.Photo {
		t.Errorf("versions %d puis %d", first.Photo, second.Photo)
	}
	// Modifier la fiche garde la photo.
	a.call("PATCH", path, obj{"name": "Chinon Vieilles Vignes"}, 200, &w)
	if w.Photo != second.Photo || w.Alcohol != 12.5 {
		t.Errorf("après modification : %+v", w)
	}
	resp, err := http.Get(a.url + path + "/photo")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if data, _ := io.ReadAll(resp.Body); !bytes.Equal(data, append(jpeg, '2')) || resp.Header.Get("Content-Type") != "image/jpeg" {
		t.Errorf("photo reçue : %q, %s", data, resp.Header.Get("Content-Type"))
	}
	a.call("DELETE", path+"/photo", nil, 200, &w)
	if w.Photo != 0 {
		t.Errorf("photo non retirée : %+v", w)
	}
	a.call("GET", path+"/photo", nil, 404, nil)

	send(path, jpeg, 200)
	a.call("DELETE", path, nil, 200, nil)
	var left int
	if err := a.api.store.db.QueryRow("SELECT COUNT(*) FROM photos").Scan(&left); err != nil || left != 0 {
		t.Errorf("%d photos sans vin, %v", left, err)
	}
}

// Un code-barres peut servir à plusieurs millésimes, mais pas deux fois au même.
func TestBarcodeSharedByVintages(t *testing.T) {
	a := newApp(t)
	w := obj{"name": "Muscadet", "color": "blanc", "barcode": " 123456789012 ", "vintage": 2022}
	a.create(w)
	a.call("POST", "/api/wines", w, 409, nil)
	w["vintage"] = 2021
	second := a.create(w)
	a.call("PATCH", fmt.Sprintf("/api/wines/%d", second.ID), obj{"vintage": 2022}, 409, nil)
	// Sans code-barres, rien ne distingue une erreur d'un vin du même nom.
	a.create(obj{"name": "Muscadet", "color": "blanc"})
	a.create(obj{"name": "Muscadet", "color": "blanc"})

	for _, code := range []string{"123456789012", "0123456789012"} { // UPC-A et EAN-13 équivalents
		var found struct {
			Barcode string
			Wines   []Wine
		}
		a.call("GET", "/api/barcodes/"+code, nil, 200, &found)
		if found.Barcode != "0123456789012" || len(found.Wines) != 2 || found.Wines[0].Vintage != 2021 || found.Wines[1].Vintage != 2022 {
			t.Errorf("%s : %+v", code, found)
		}
	}
}

func TestStats(t *testing.T) {
	a := newApp(t)
	ctx := context.Background()
	a.create(obj{"name": "A", "color": "rouge", "region": "Bordeaux", "quantity": 6, "price": 12.499, "vintage": 2019, "grapes": "merlot,  Cabernet Franc,Merlot,"})
	a.create(obj{"name": "A", "color": "rouge", "region": "Bordeaux", "quantity": 1, "price": 10, "vintage": 2020})
	b := a.create(obj{"name": "B", "color": "rouge", "region": "Bordeaux", "quantity": 3})
	c := a.create(obj{"name": "C", "color": "blanc", "region": "Bordeaux", "quantity": 2})
	d := a.create(obj{"name": "D", "color": "rose", "quantity": 1})
	a.move(b, -1, 200)
	a.move(b, -2, 200) // épuisé
	undone := a.move(c, -1, 200)
	a.call("DELETE", fmt.Sprintf("/api/wines/%d/movements/%d", c.ID, undone.Movement), nil, 200, nil)
	a.call("PATCH", fmt.Sprintf("/api/wines/%d", c.ID), obj{"quantity": 1}, 200, nil) // correction : pas une sortie
	a.move(d, -1, 200)
	if _, err := a.api.store.db.ExecContext(ctx, "UPDATE movements SET created_at = ? WHERE wine_id = ?", time.Now().AddDate(-2, 0, 0).Unix(), d.ID); err != nil {
		t.Fatal(err)
	}
	var got []Stat
	a.call("GET", "/api/stats", nil, 200, &got)
	want := []Stat{
		{"blanc", "Bordeaux", 0, "", Count{1, 1}, Count{}, 0, 1},
		{"rose", "", 0, "", Count{}, Count{}, 0, 0}, // bue il y a plus d'un an
		{"rouge", "Bordeaux", 0, "", Count{}, Count{1, 3}, 0, 0},
		{"rouge", "Bordeaux", 2019, "Merlot, Cabernet franc", Count{1, 6}, Count{}, 75, 0},
		{"rouge", "Bordeaux", 2020, "", Count{1, 1}, Count{}, 10, 0},
	}
	if !slices.Equal(got, want) {
		t.Errorf("statistiques\n  %+v\nattendu\n  %+v", got, want)
	}
}

func TestReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cave.db")
	for i := range 2 {
		s, err := openStore(path)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.Create(context.Background(), Wine{Name: "A", Color: "rouge"}); err != nil {
			t.Fatal(err)
		}
		if list, _ := s.List(context.Background()); len(list) != i+1 {
			t.Errorf("ouverture %d : %d vins", i+1, len(list))
		}
		s.Close()
	}
}

// Une cave créée avant l'avis et le commentaire garde ses vins.
func TestUpgrade(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cave.db")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(schema + `
INSERT INTO wines (barcode, name, color, region, appellation, vintage, quantity, price, rating)
VALUES ('', 'Chinon', 'rouge', 'Loire', '', 2020, 3, 8.5, 3.8)`); err != nil {
		t.Fatal(err)
	}
	db.Close()

	s, err := openStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	list, err := s.List(context.Background())
	want := Wine{ID: 1, Name: "Chinon", Color: "rouge", Region: "Loire", Vintage: 2020, Quantity: 3, Price: 8.5, Rating: 3.8}
	if err != nil || len(list) != 1 || list[0] != want {
		t.Errorf("après mise à jour : %+v, %v", list, err)
	}
}

func TestStaticAndCSRF(t *testing.T) {
	a := newApp(t)
	for path, mime := range map[string]string{
		"/":                               "text/html; charset=utf-8",
		"/app.js":                         "text/javascript; charset=utf-8",
		"/appellations.json":              "application/json",
		"/manifest.webmanifest":           "application/manifest+json",
		"/vendor/zxing/zxing_reader.wasm": "application/wasm",
		"/icons/icon-192.png":             "image/png",
	} {
		resp, err := http.Get(a.url + path)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != 200 || resp.Header.Get("Content-Type") != mime {
			t.Errorf("%s : %d %s", path, resp.StatusCode, resp.Header.Get("Content-Type"))
		}
	}
	resp, err := http.Get(a.url + "/sw.js")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if sw, _ := io.ReadAll(resp.Body); bytes.Contains(sw, []byte("'shell-__VERSION__'")) {
		t.Error("version du service worker non remplacée")
	}
	// Tout fichier que le service worker met en cache doit exister : un seul
	// manquant empêche son installation.
	sw, _ := webFS.ReadFile("web/sw.js")
	list, _, _ := strings.Cut(strings.SplitN(string(sw), "FILES = [", 2)[1], "]")
	for i, name := range strings.Split(list, "'") {
		if i%2 == 1 && name != "/" {
			if _, err := webFS.ReadFile("web" + name); err != nil {
				t.Errorf("sw.js : %v", err)
			}
		}
	}

	req, _ := http.NewRequest("POST", a.url+"/api/wines", strings.NewReader(`{"name":"x","color":"rouge"}`))
	req.Header.Set("Origin", "https://ailleurs.example")
	resp2, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp2.Body.Close()
	if resp2.StatusCode != http.StatusForbidden {
		t.Errorf("requête d'un autre site acceptée : %d", resp2.StatusCode)
	}
}
