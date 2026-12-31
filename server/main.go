// Command buddy-vision is the server behind the Buddy Vision app: it signs people in and talks
// ONVIF to the cameras on its network.
package main

import (
	"cmp"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/luongminhphu/buddy-vision/server/spoke"
)

func main() {
	slog.SetDefault(slog.New(noteLog{slog.NewTextHandler(os.Stderr, nil)}))
	if err := start(); err != nil {
		slog.Error("stopped", "err", err)
		os.Exit(1)
	}
}

func start() (err error) {
	if len(os.Args) == 2 && os.Args[1] == "address" {
		return keepAddress() // it needs no key, see sharedaddress.go
	}
	key, err := base64.StdEncoding.DecodeString(os.Getenv("BV_SECRET_KEY"))
	if err != nil || len(key) != 32 {
		return errors.New("BV_SECRET_KEY must be 32 bytes in base64: openssl rand -base64 32")
	}
	database := os.Getenv("BV_DATABASE_URL")
	if database == "" {
		return errors.New("set BV_DATABASE_URL to a PostgreSQL address, such as postgres://user:password@host/name")
	}
	if onBuddyOS() {
		if err := prepareBuddyOS(); err != nil {
			return err
		}
		if file := os.Getenv("BUDDY_ALIVE"); file != "" {
			go tellAlive(context.Background(), "https://127.0.0.1"+httpsAddress()+"/alive", file)
		}
	}
	pair, err := openPair()
	if err != nil {
		return fmt.Errorf("read %s: %w", hubDir, err)
	}
	public := strings.TrimSuffix(os.Getenv("BV_PUBLIC_URL"), "/")
	if len(os.Args) == 1 && pair.follows() {
		return follow(pair, database, public, key)
	}
	defer func() {
		// Such as a new version that can't open the data: the other machine leads by now, and this one is of use as the second.
		if err != nil && len(os.Args) == 1 && (&app{pair: pair, public: public}).outranked(context.Background()) {
			slog.Error("this hub can't lead, so it follows", "err", err)
			err = pair.change(func(s *pairState) { s.Second = true })
		}
	}()
	st, err := openStore(database, key)
	if err != nil {
		return fmt.Errorf("open the database: %w", err) // pgx leaves the password out
	}
	defer st.db.Close()
	if err := st.endLostUpgrades(); err != nil {
		return err
	}
	go thisBuild() // takes a small computer a while, and nobody has to wait for it

	if len(os.Args) > 1 {
		if len(os.Args) != 3 || os.Args[1] != "reset-mfa" {
			return errors.New("usage: buddy-vision [reset-mfa <Google email or Entra object ID>]")
		}
		users, err := st.users()
		if err != nil {
			return err
		}
		for _, u := range users {
			if strings.EqualFold(u.Principal, os.Args[2]) {
				return st.resetMFA(u.ID)
			}
		}
		return errNotFound
	}

	if !strings.HasPrefix(public, "https://") {
		return errors.New("BV_PUBLIC_URL must be the https:// address the app uses")
	}
	a := &app{store: st, pair: pair, auth: newAuth(), conns: map[string]cachedConn{}, missed: map[string]int{}, channelNews: map[string]channelNews{}, silent: map[string]string{}, shots: map[string]*shot{}, rain: map[int64]*rainWatch{}, shrinking: make(chan struct{}, 2), learning: make(chan struct{}, 1), learned: map[string]sunView{}, openFaces: openFaces, lenses: make(chan struct{}, 1)}
	a.people.prepare()
	a.loadAI()
	a.public = public
	if err := a.loadProviders(); err != nil {
		return err
	}
	if err := a.loadMail(); err != nil {
		return err
	}
	a.sendMail = a.sendCode
	if len(a.signIns()) == 0 {
		return errors.New("set GOOGLE_CLIENT_ID, ENTRA_CLIENT_ID or BV_SMTP_HOST")
	}
	a.passkeys = newRelyingParty(public) // after the check above: a passkey alone lets nobody new in
	a.push = &pusher{}
	if a.push.apple, err = applePusherFromEnv(); err != nil {
		return err
	}
	if a.push.web, err = newWebPusher(key, public); err != nil {
		return err
	}
	for _, entry := range strings.FieldsFunc(os.Getenv("BV_ADMINS"), func(r rune) bool { return r == ',' || r == ' ' }) {
		provider, principal, _ := strings.Cut(entry, ":")
		principal, err := checkPrincipal(provider, principal)
		if err != nil {
			return fmt.Errorf("BV_ADMINS entry %q must be google:<email>, email:<email> or entra:<object ID>", entry)
		}
		if err := st.putUser(provider, principal, admin); err != nil {
			return err
		}
		a.admins = append(a.admins, provider+":"+principal)
	}
	if len(a.admins) == 0 {
		return errors.New("BV_ADMINS must name at least one admin, such as google:you@gmail.com")
	}

	if a.outranked(context.Background()) {
		return a.stepDown() // and start again as the second
	}

	a.live = newLiveManager()
	defer a.live.close()

	srv := &http.Server{Addr: firstNonEmpty(os.Getenv("BV_LISTEN"), ":8080"), Handler: a.routes(),
		ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 2 * time.Minute}
	srv.RegisterOnShutdown(a.live.close) // live viewers would hold up the restart
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	a.restart = stop
	go spoke.Steady(ctx, a.watchCovers)
	go spoke.Steady(ctx, a.watchBackups)
	go spoke.Steady(ctx, a.watchClouds)
	go spoke.Steady(ctx, a.watchXiaomi)
	go spoke.Steady(ctx, a.watchEvents)
	go spoke.Steady(ctx, a.watchQuestions)
	go spoke.Steady(ctx, a.watchHouse)
	go spoke.Steady(ctx, a.watchChildren)
	go spoke.Steady(ctx, a.watchPeople)
	go spoke.Steady(ctx, a.watchChip)
	go spoke.Steady(ctx, a.watchAutomations)
	go spoke.Steady(ctx, a.watchHealth)
	go spoke.Steady(ctx, a.watchHomes)
	zigbeeStopped := a.startZigbee(ctx)
	go spoke.Steady(ctx, a.watchNodes)
	go spoke.Steady(ctx, a.watchGadgets)
	go spoke.Steady(ctx, a.watchRouter)
	flowsKept := make(chan struct{})
	go func() { spoke.Steady(ctx, a.watchFlows); close(flowsKept) }()
	go a.watchStuck(ctx)
	go spoke.Steady(ctx, a.watchSun)
	go spoke.Steady(ctx, a.watchAddress)
	go spoke.Steady(ctx, watchSystem)
	go spoke.Steady(ctx, func(ctx context.Context) { a.watchCertificate(ctx, true) })
	go spoke.Steady(ctx, a.watchActivity)
	go spoke.Steady(ctx, a.watchFirmware)
	go spoke.Steady(ctx, a.watchPair)
	failed := make(chan error, 1)
	go func() { failed <- a.serve(srv) }()
	slog.Info("listening", "addr", cmp.Or(httpsAddress(), srv.Addr), "url", public)
	select {
	case err := <-failed:
		return err
	case <-ctx.Done():
	}
	shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second) // Docker kills after 10
	defer cancel()
	err = srv.Shutdown(shutdown)
	select {
	case <-flowsKept: // the last reports from the router are written
	case <-shutdown.Done():
	}
	select {
	case <-zigbeeStopped: // before another hub may run the same network
	case <-shutdown.Done():
	}
	if rest := a.pair.after.Load(); rest != nil {
		(*rest)()
	}
	return err
}
