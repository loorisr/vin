package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

var (
	errNotFound     = errors.New("vin introuvable")
	errInsufficient = errors.New("il n'y a pas autant de bouteilles en cave")
	errDuplicate    = errors.New("ce vin est déjà dans la cave, avec ce code-barres et ce millésime")
	errNotLast      = errors.New("seul le dernier mouvement peut être annulé")
)

// Un même code-barres sert souvent à tous les millésimes d'un vin : il ne
// suffit donc pas à l'identifier.
const schema = `
CREATE TABLE IF NOT EXISTS wines (
	id          INTEGER PRIMARY KEY,
	barcode     TEXT NOT NULL,    -- vide si inconnu
	name        TEXT NOT NULL,
	color       TEXT NOT NULL,
	region      TEXT NOT NULL,    -- vide si inconnue
	appellation TEXT NOT NULL,    -- vide si inconnue
	vintage     INTEGER NOT NULL, -- 0 : sans millésime
	quantity    INTEGER NOT NULL CHECK (quantity >= 0),
	price       REAL NOT NULL,    -- euros par bouteille, 0 si inconnu
	rating      REAL NOT NULL     -- sur 5, 0 si inconnue
);
CREATE UNIQUE INDEX IF NOT EXISTS wines_barcode ON wines(barcode, vintage, name) WHERE barcode <> '';
CREATE TABLE IF NOT EXISTS movements (
	id         INTEGER PRIMARY KEY AUTOINCREMENT, -- jamais réutilisé : un téléphone peut demander une annulation en retard
	wine_id    INTEGER NOT NULL REFERENCES wines(id) ON DELETE CASCADE,
	delta      INTEGER NOT NULL,
	correction INTEGER NOT NULL, -- quantité corrigée dans la fiche : ni entrée, ni bouteille bue
	created_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS movements_wine ON movements(wine_id, id);
CREATE TABLE IF NOT EXISTS photos (
	wine_id INTEGER PRIMARY KEY REFERENCES wines(id) ON DELETE CASCADE,
	data    BLOB NOT NULL
);`

// addedColumns complète la table wines, y compris celle d'une cave créée par une
// version précédente. Chaque colonne a une valeur par défaut pour les vins déjà
// enregistrés.
var addedColumns = []struct{ name, definition string }{
	{"opinion", "INTEGER NOT NULL DEFAULT 0"}, // avis personnel : 1 aimé, -1 pas aimé, 0 sans avis
	{"comment", "TEXT NOT NULL DEFAULT ''"},
	{"alcohol", "REAL NOT NULL DEFAULT 0"},  // % vol., 0 si inconnu
	{"grapes", "TEXT NOT NULL DEFAULT ''"},  // cépages séparés par « , »
	{"photo", "INTEGER NOT NULL DEFAULT 0"}, // version de la photo, voir Wine
}

type Wine struct {
	ID          int64  `json:"id"`
	Barcode     string `json:"barcode"`
	Name        string `json:"name"`
	Color       string `json:"color"` // voir colors
	Region      string `json:"region"`
	Appellation string `json:"appellation"`
	Vintage     int    `json:"vintage"` // 0 : sans millésime
	Quantity    int    `json:"quantity"`

	Price  float64 `json:"price"`  // euros par bouteille, 0 si inconnu
	Rating float64 `json:"rating"` // sur 5, 0 si inconnue

	Opinion int    `json:"opinion"` // avis personnel : 1 aimé, -1 pas aimé, 0 sans avis
	Comment string `json:"comment"`

	Alcohol float64 `json:"alcohol"` // % vol., 0 si inconnu
	Grapes  string  `json:"grapes"`  // cépages séparés par « , », vide si inconnus
	// Version de la photo, 0 s'il n'y en a pas. Elle change avec la photo : son
	// adresse aussi, et les téléphones peuvent donc la garder en cache.
	Photo int64 `json:"photo"`
}

// WinePatch ne modifie que les champs non nil.
type WinePatch struct {
	Barcode     *string `json:"barcode"`
	Name        *string `json:"name"`
	Color       *string `json:"color"`
	Region      *string `json:"region"`
	Appellation *string `json:"appellation"`
	Vintage     *int    `json:"vintage"`
	Quantity    *int    `json:"quantity"`

	Price  *float64 `json:"price"`
	Rating *float64 `json:"rating"`

	Opinion *int    `json:"opinion"`
	Comment *string `json:"comment"`

	Alcohol *float64 `json:"alcohol"`
	Grapes  *string  `json:"grapes"`
}

// Stat compte les bouteilles de même catégorie, région, millésime et cépages :
// l'interface les additionne selon le graphique.
type Stat struct {
	Color   string `json:"color"`
	Region  string `json:"region"`
	Vintage int    `json:"vintage"` // 0 : sans millésime
	Grapes  string `json:"grapes"`
	Stock   Count  `json:"stock"`
	Drunk   Count  `json:"drunk"` // depuis un an

	Value    float64 `json:"value"`    // euros en cave
	Unpriced int     `json:"unpriced"` // vins en cave dont le prix est inconnu
}

type Count struct {
	Wines   int `json:"wines"`
	Bottles int `json:"bottles"`
}

type Store struct{ db *sql.DB }

func openStore(path string) (*Store, error) {
	// temp_store=MEMORY : l'image scratch n'a pas de répertoire /tmp.
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=foreign_keys(1)&_pragma=temp_store(MEMORY)&_pragma=busy_timeout(5000)")
	if err != nil {
		return nil, err
	}
	// Une seule connexion : les écritures sont sérialisées, pas de SQLITE_BUSY.
	db.SetMaxOpenConns(1)
	if err := migrate(db); err != nil {
		db.Close()
		return nil, fmt.Errorf("ouverture de la base %s : %w", path, err)
	}
	return &Store{db}, nil
}

// migrate crée les tables, ou ajoute à une base existante ce qui lui manque.
func migrate(db *sql.DB) error {
	if _, err := db.Exec(schema); err != nil {
		return err
	}
	for _, c := range addedColumns {
		var exists bool
		if err := db.QueryRow("SELECT COUNT(*) > 0 FROM pragma_table_info('wines') WHERE name = ?", c.name).Scan(&exists); err != nil {
			return err
		}
		if exists {
			continue
		}
		if _, err := db.Exec("ALTER TABLE wines ADD COLUMN " + c.name + " " + c.definition); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) Close() error { return s.db.Close() }

const selectWine = "SELECT id, barcode, name, color, region, appellation, vintage, quantity, price, rating, opinion, comment, alcohol, grapes, photo FROM wines "

func scanWine(row interface{ Scan(...any) error }) (Wine, error) {
	var w Wine
	err := row.Scan(&w.ID, &w.Barcode, &w.Name, &w.Color, &w.Region, &w.Appellation, &w.Vintage, &w.Quantity, &w.Price, &w.Rating, &w.Opinion, &w.Comment, &w.Alcohol, &w.Grapes, &w.Photo)
	if errors.Is(err, sql.ErrNoRows) {
		err = errNotFound
	}
	return w, err
}

func getWine(ctx context.Context, tx *sql.Tx, id int64) (Wine, error) {
	return scanWine(tx.QueryRowContext(ctx, selectWine+"WHERE id = ?", id))
}

func (s *Store) List(ctx context.Context) ([]Wine, error) {
	return s.query(ctx, selectWine+"ORDER BY id")
}

// ByBarcode renvoie les millésimes connus de ce code, du plus ancien au plus récent.
func (s *Store) ByBarcode(ctx context.Context, code string) ([]Wine, error) {
	return s.query(ctx, selectWine+"WHERE barcode = ? ORDER BY vintage, name", code)
}

func (s *Store) query(ctx context.Context, query string, args ...any) ([]Wine, error) {
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []Wine{}
	for rows.Next() {
		w, err := scanWine(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, w)
	}
	return list, rows.Err()
}

func (s *Store) Create(ctx context.Context, w Wine) (Wine, error) {
	return s.inTx(ctx, func(tx *sql.Tx) (int64, error) {
		res, err := tx.ExecContext(ctx,
			"INSERT INTO wines (barcode, name, color, region, appellation, vintage, quantity, price, rating, opinion, comment, alcohol, grapes) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)",
			w.Barcode, w.Name, w.Color, w.Region, w.Appellation, w.Vintage, w.Quantity, w.Price, w.Rating, w.Opinion, w.Comment, w.Alcohol, w.Grapes)
		if err != nil {
			return 0, duplicateErr(err)
		}
		id, err := res.LastInsertId()
		if err != nil || w.Quantity == 0 {
			return id, err
		}
		_, err = addMovement(ctx, tx, id, w.Quantity, false)
		return id, err
	})
}

func (s *Store) Update(ctx context.Context, id int64, patch WinePatch) (Wine, error) {
	return s.inTx(ctx, func(tx *sql.Tx) (int64, error) {
		before, err := getWine(ctx, tx, id)
		if err != nil {
			return 0, err
		}
		w := before
		patch.apply(&w)
		_, err = tx.ExecContext(ctx,
			"UPDATE wines SET barcode = ?, name = ?, color = ?, region = ?, appellation = ?, vintage = ?, quantity = ?, price = ?, rating = ?, opinion = ?, comment = ?, alcohol = ?, grapes = ? WHERE id = ?",
			w.Barcode, w.Name, w.Color, w.Region, w.Appellation, w.Vintage, w.Quantity, w.Price, w.Rating, w.Opinion, w.Comment, w.Alcohol, w.Grapes, id)
		if err != nil {
			return 0, duplicateErr(err)
		}
		if w.Quantity != before.Quantity {
			_, err = addMovement(ctx, tx, id, w.Quantity-before.Quantity, true)
		}
		return id, err
	})
}

// Move ajoute des bouteilles, ou en retire si delta est négatif, sans jamais
// passer sous zéro. Le mouvement créé est renvoyé pour pouvoir être annulé.
func (s *Store) Move(ctx context.Context, id int64, delta int) (Wine, int64, error) {
	var movement int64
	w, err := s.inTx(ctx, func(tx *sql.Tx) (int64, error) {
		w, err := getWine(ctx, tx, id)
		if err != nil {
			return 0, err
		}
		if w.Quantity+delta < 0 {
			return 0, errInsufficient
		}
		if w.Quantity+delta > maxQuantity {
			return 0, errBadQuantity
		}
		if _, err := tx.ExecContext(ctx, "UPDATE wines SET quantity = quantity + ? WHERE id = ?", delta, id); err != nil {
			return 0, err
		}
		movement, err = addMovement(ctx, tx, id, delta, false)
		return id, err
	})
	return w, movement, err
}

// Undo efface le dernier mouvement et rétablit la quantité d'avant : une erreur
// de manipulation ne doit pas fausser les statistiques.
func (s *Store) Undo(ctx context.Context, id, movement int64) (Wine, error) {
	return s.inTx(ctx, func(tx *sql.Tx) (int64, error) {
		if _, err := getWine(ctx, tx, id); err != nil {
			return 0, err
		}
		var last int64
		var delta int
		err := tx.QueryRowContext(ctx, "SELECT id, delta FROM movements WHERE wine_id = ? ORDER BY id DESC LIMIT 1", id).Scan(&last, &delta)
		if errors.Is(err, sql.ErrNoRows) || (err == nil && last != movement) {
			return 0, errNotLast
		}
		if err != nil {
			return 0, err
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM movements WHERE id = ?", movement); err != nil {
			return 0, err
		}
		_, err = tx.ExecContext(ctx, "UPDATE wines SET quantity = quantity - ? WHERE id = ?", delta, id)
		return id, err
	})
}

// SetPhoto remplace la photo du vin, ou la retire si data est vide.
func (s *Store) SetPhoto(ctx context.Context, id int64, data []byte) (Wine, error) {
	return s.inTx(ctx, func(tx *sql.Tx) (int64, error) {
		w, err := getWine(ctx, tx, id)
		if err != nil {
			return 0, err
		}
		var version int64
		if len(data) == 0 {
			_, err = tx.ExecContext(ctx, "DELETE FROM photos WHERE wine_id = ?", id)
		} else {
			version = max(time.Now().UnixMilli(), w.Photo+1)
			_, err = tx.ExecContext(ctx, "INSERT OR REPLACE INTO photos (wine_id, data) VALUES (?, ?)", id, data)
		}
		if err != nil {
			return 0, err
		}
		_, err = tx.ExecContext(ctx, "UPDATE wines SET photo = ? WHERE id = ?", version, id)
		return id, err
	})
}

func (s *Store) Photo(ctx context.Context, id int64) ([]byte, error) {
	var data []byte
	err := s.db.QueryRowContext(ctx, "SELECT data FROM photos WHERE wine_id = ?", id).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		err = errNotFound
	}
	return data, err
}

// Delete efface le vin et ses mouvements, y compris des statistiques.
func (s *Store) Delete(ctx context.Context, id int64) error {
	res, err := s.db.ExecContext(ctx, "DELETE FROM wines WHERE id = ?", id)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return errors.Join(err, errNotFound)
	}
	return nil
}

// Stats compte ce qui est en cave et ce qui en est sorti depuis since.
func (s *Store) Stats(ctx context.Context, since time.Time) ([]Stat, error) {
	rows, err := s.db.QueryContext(ctx, `
SELECT color, region, vintage, grapes, COUNT(*) FILTER (WHERE quantity > 0), SUM(quantity), COUNT(bottles), COALESCE(SUM(bottles), 0),
	round(SUM(quantity * price), 2), COUNT(*) FILTER (WHERE quantity > 0 AND price = 0)
FROM wines LEFT JOIN (
	SELECT wine_id, -SUM(delta) AS bottles FROM movements
	WHERE delta < 0 AND NOT correction AND created_at >= ? GROUP BY wine_id
) ON wine_id = wines.id
GROUP BY color, region, vintage, grapes ORDER BY color, region, vintage, grapes`, since.Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []Stat{}
	for rows.Next() {
		var st Stat
		if err := rows.Scan(&st.Color, &st.Region, &st.Vintage, &st.Grapes, &st.Stock.Wines, &st.Stock.Bottles, &st.Drunk.Wines, &st.Drunk.Bottles, &st.Value, &st.Unpriced); err != nil {
			return nil, err
		}
		list = append(list, st)
	}
	return list, rows.Err()
}

// inTx exécute fn dans une transaction et renvoie le vin tel qu'il est après
// modification.
func (s *Store) inTx(ctx context.Context, fn func(*sql.Tx) (int64, error)) (Wine, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Wine{}, err
	}
	defer tx.Rollback()
	id, err := fn(tx)
	if err != nil {
		return Wine{}, err
	}
	w, err := getWine(ctx, tx, id)
	if err != nil {
		return Wine{}, err
	}
	return w, tx.Commit()
}

func addMovement(ctx context.Context, tx *sql.Tx, id int64, delta int, correction bool) (int64, error) {
	res, err := tx.ExecContext(ctx, "INSERT INTO movements (wine_id, delta, correction, created_at) VALUES (?, ?, ?, ?)",
		id, delta, correction, time.Now().Unix())
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

func (patch WinePatch) apply(w *Wine) {
	set(&w.Barcode, patch.Barcode)
	set(&w.Name, patch.Name)
	set(&w.Color, patch.Color)
	set(&w.Region, patch.Region)
	set(&w.Appellation, patch.Appellation)
	set(&w.Vintage, patch.Vintage)
	set(&w.Quantity, patch.Quantity)
	set(&w.Price, patch.Price)
	set(&w.Rating, patch.Rating)
	set(&w.Opinion, patch.Opinion)
	set(&w.Comment, patch.Comment)
	set(&w.Alcohol, patch.Alcohol)
	set(&w.Grapes, patch.Grapes)
}

func set[T any](field, value *T) {
	if value != nil {
		*field = *value
	}
}

func duplicateErr(err error) error {
	var se *sqlite.Error
	if errors.As(err, &se) && se.Code() == sqlite3.SQLITE_CONSTRAINT_UNIQUE {
		return errDuplicate
	}
	return err
}
