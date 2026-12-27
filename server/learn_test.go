package main

import (
	"errors"
	"math"
	"testing"
	"time"
)

func TestTeaches(t *testing.T) {
	at := func(how float64) []float64 { return []float64{how, math.Sqrt(1 - how*how), 0} } // this alike to Lan's photo
	known := []knownFace{{named{ID: 1}, []float64{1, 0, 0}, taken}, {named{ID: 1}, []float64{.5, -.866, 0}, learned}, {named{ID: 2}, []float64{0, 0, 1}, taken}}
	other := append(known[:len(known):len(known)], knownFace{named{ID: 2}, at(.62), taken})
	for name, c := range map[string]struct {
		numbers []float64
		known   []knownFace
		source  string
		want    bool
	}{
		"certain":                          {at(.7), known, learned, true},
		"nothing new":                      {at(.95), known, learned, false},
		"only like what was learned alone": {[]float64{.45, -.5, .1}, known, learned, false},
		"near somebody else":               {at(.7), other, learned, false},
		"a person said so":                 {[]float64{.35, 0, .2}, known, confirmed, true},
		"a mistake":                        {[]float64{.1, 0, .2}, known, confirmed, false},
		"rather somebody else":             {[]float64{.35, 0, .5}, known, confirmed, false},
	} {
		if got := teaches(c.numbers, 1, c.known, c.source); got != c.want {
			t.Errorf("%s: %v", name, got)
		}
	}
}

func TestLearnFace(t *testing.T) {
	a := testApp(t)
	id, err := a.store.saveSubject(subject{Kind: "person", Name: "Lan"})
	if err != nil {
		t.Fatal(err)
	}
	count := func() (n int) {
		a.store.db.QueryRow(`SELECT count(*) FROM subject_faces WHERE source = 'learned'`).Scan(&n)
		return n
	}
	now := time.Now()
	learn := func(group int64, at time.Time) {
		t.Helper()
		if err := a.store.learnFace(id, group, []float64{1, 0}, learned, at); err != nil {
			t.Fatal(err)
		}
	}
	learn(1, now)
	if count() != 0 {
		t.Fatal("a face was learned without consent")
	}
	if _, err := a.store.addFace(household, id, face{Numbers: []float64{1, 0}}, "Lan", false); err != nil {
		t.Fatal(err)
	}
	for _, group := range []int64{1, 1, 2, 3} {
		learn(group, now)
	}
	if count() != learnDaily {
		t.Error("learned in one day:", count())
	}
	for day := range 20 {
		learn(int64(10+day), now.AddDate(0, 0, day+2))
	}
	if count() != learnedKept {
		t.Error("kept:", count())
	}
	if list, _ := a.store.subjects(scope{all: true}); list[0].Faces != 1 || list[0].Learned != learnedKept {
		t.Errorf("%+v", list[0])
	}
	a.store.answered(29, 0, now) // the newest was somebody else
	if count() != learnedKept-1 {
		t.Error("a mistake stays learned:", count())
	}
	a.store.removeFaces(household, id)
	if count() != 0 {
		t.Error("learned faces outlive the consent")
	}
}

// A sister looks alike: the app asks, and remembers both when somebody says so.
func TestSisters(t *testing.T) {
	a := testApp(t)
	var ids []int64
	for _, name := range []string{"Lan", "Mai"} {
		id, err := a.store.saveSubject(subject{Kind: "person", Name: name})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	lan, mai, again := []float64{1, 0}, []float64{.6, .8}, []float64{.7, .71}
	add := func(id int64, numbers []float64, other bool) error {
		_, err := a.store.addFace(household, id, face{Numbers: numbers}, "Ba", other)
		return err
	}
	if err := add(ids[0], lan, false); err != nil {
		t.Fatal(err)
	}
	var refused apiError
	if err := add(ids[1], mai, false); !errors.As(err, &refused) || refused.code != "looks_like" {
		t.Error("nobody was asked:", err)
	}
	if err := add(ids[1], mai, true); err != nil {
		t.Error("she can't be added:", err)
	}
	if err := add(ids[1], again, false); err != nil {
		t.Error("asked again though it is more like herself:", err)
	}
	known, _ := a.store.knownFaces(household)
	if who := whose(face{Numbers: mai}, known); who == nil || who.Name != "Mai" {
		t.Error("she is not known:", who)
	}
}

func TestChance(t *testing.T) {
	l := answers{byFace: nil}
	for i := range 40 { // alike above 0.6 was right, below it was right every other time
		l[byFace] = append(l[byFace], judged{.7 + float64(i)/1000, true}, judged{.5 - float64(i)/1000, i%2 == 0})
	}
	if high, low := l.chance(byFace, .8), l.chance(byFace, .46); high != 96 || low != 50 {
		t.Error(high, low)
	}
	if got := l.chance(byClothes, .8); got != 0 {
		t.Error("a chance out of nothing:", got)
	}
	if l.needed() != 0 || (answers{byFace: make([]judged, 4)}).needed() != 6 {
		t.Error("the missing answers are counted wrongly")
	}
}
