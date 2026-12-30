package main

import (
	"cmp"
	"crypto/rand"
	"database/sql"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// PostgreSQL on Buddy OS comes without what nothing here uses, though its catalog still names it.
func TestTheDatabaseIsOnlyAskedForWhatBuddyOSHas(t *testing.T) {
	files, _ := filepath.Glob("*.go")
	missing := regexp.MustCompile(`(?i)\bDO \$|plpgsql|to_tsvector|to_tsquery|CREATE EXTENSION|COLLATE "?[a-z]{2}[-_]`)
	for _, name := range files {
		raw, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		if found := missing.Find(raw); found != nil && name != "store_test.go" {
			t.Errorf("%s: %q is not there on Buddy OS, see os/hub/postgres.sh", name, found)
		}
	}
}

func TestNamesAreSortedAgainByNewerRules(t *testing.T) {
	st := testStore(t)
	name := "sorted" + strings.ToLower(rand.Text())
	if _, err := st.db.Exec(`CREATE DATABASE ` + name + ` LOCALE_PROVIDER icu ICU_LOCALE 'vi' TEMPLATE template0`); err != nil {
		t.Fatal(err)
	}
	address := cmp.Or(os.Getenv("BV_TEST_DATABASE_URL"), "postgres://postgres:test@127.0.0.1:5432/postgres")
	u, _ := url.Parse(address)
	u.Path = "/" + name
	db, err := sql.Open("pgx", u.String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close(); st.db.Exec(`DROP DATABASE ` + name) })
	index := func() (made int64, old bool) {
		if err := db.QueryRow(`SELECT pg_relation_filenode('names_name_idx'), datcollversion IS DISTINCT FROM pg_database_collation_actual_version(oid) FROM pg_database WHERE datname = $1`, name).Scan(&made, &old); err != nil {
			t.Fatal(err)
		}
		return
	}
	if _, err := db.Exec(`CREATE TABLE names (name TEXT); CREATE INDEX ON names (name)`); err != nil {
		t.Fatal(err)
	}
	before, _ := index()
	if sortAgain(db); func() int64 { n, _ := index(); return n }() != before {
		t.Error("made anew for nothing")
	}
	if _, err := db.Exec(`UPDATE pg_database SET datcollversion = 'old' WHERE datname = $1`, name); err != nil {
		t.Fatal(err)
	}
	sortAgain(db)
	if now, old := index(); now == before || old {
		t.Errorf("not made anew: index %d, was %d, old rules %v", now, before, old)
	}
}
