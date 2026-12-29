package main

import (
	"sync"
	"testing"
	"time"
)

func TestStuck(t *testing.T) {
	var fine, kept sync.Mutex
	if name := held(map[string]sync.Locker{"fine": &fine}, time.Second); name != "" {
		t.Fatal(name, "is free")
	}
	kept.Lock()
	if name := held(map[string]sync.Locker{"fine": &fine, "kept": &kept}, 50*time.Millisecond); name != "kept" {
		t.Fatalf("found %q", name)
	}

	st := testStore(t)
	if st.noConnection(t.Context(), time.Second) {
		t.Fatal("the database answers")
	}
	st.db.SetMaxOpenConns(1)
	conn, err := st.db.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if !st.noConnection(t.Context(), 50*time.Millisecond) {
		t.Fatal("nobody gets a connection")
	}
	conn.Close()
}
