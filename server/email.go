package main

import (
	"crypto/rand"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"log/slog"
	"math/big"
	"mime"
	"net"
	"net/http"
	"net/mail"
	"net/smtp"
	"os"
	"strings"
	"time"

	"github.com/luongminhphu/buddy-vision/server/spoke"
)

// Sign-in with a code sent by email. The code proves the mailbox, as Google proves an account,
// so the code from the authenticator app still follows.

const (
	maxMails       = 5 // per address in failureWindow
	maxMailGuesses = 5 // per code
)

var mailRoots *x509.CertPool // nil: the system's; tests set their own

type mailer struct{ addr, host, user, password, from string }

func mailerFromEnv() (*mailer, error) {
	if os.Getenv("BV_SMTP_HOST") == "" {
		return nil, nil
	}
	return newMailer(os.Getenv("BV_SMTP_HOST"), os.Getenv("BV_SMTP_USER"), os.Getenv("BV_SMTP_PASSWORD"), os.Getenv("BV_SMTP_FROM"))
}

func newMailer(addr, user, password, from string) (*mailer, error) {
	if !strings.Contains(addr, ":") {
		addr += ":587"
	}
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, errors.New("BV_SMTP_HOST must be a server such as smtp.gmail.com:587")
	}
	m := &mailer{addr: addr, host: host, user: user, password: password, from: firstNonEmpty(from, user)}
	if parsed, err := mail.ParseAddress(m.from); err != nil || parsed.Address != m.from {
		return nil, errors.New("BV_SMTP_FROM must be the address that codes are sent from")
	}
	return m, nil
}

// send delivers one code.
func (m *mailer) send(to, code, language string) error {
	return m.write(to, inLanguage(language, code+" là mã đăng nhập Buddy Vision"), inLanguage(language, "Mã đăng nhập Buddy Vision của bạn là "+code+"."), "",
		inLanguage(language, "Mã dùng được trong 10 phút. Đừng gửi mã này cho ai."), inLanguage(language, "Nếu bạn không đăng nhập, hãy bỏ qua thư này."))
}

// write sends one mail. It never sends one unencrypted.
func (m *mailer) write(to, subject string, lines ...string) error {
	conn, err := net.DialTimeout("tcp", m.addr, 15*time.Second)
	if err != nil {
		return err
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(time.Minute))
	secure := &tls.Config{ServerName: m.host, RootCAs: mailRoots}
	direct := strings.HasSuffix(m.addr, ":465") // encrypted from the first byte
	if direct {
		conn = tls.Client(conn, secure)
	}
	c, err := smtp.NewClient(conn, m.host)
	if err != nil {
		return err
	}
	if !direct {
		if err := c.StartTLS(secure); err != nil {
			return fmt.Errorf("mail server refused encryption: %w", err)
		}
	}
	if m.user != "" {
		if err := c.Auth(smtp.PlainAuth("", m.user, m.password, m.host)); err != nil {
			return err
		}
	}
	if err := c.Mail(m.from); err != nil {
		return err
	}
	if err := c.Rcpt(to); err != nil {
		return err
	}
	w, err := c.Data()
	if err != nil {
		return err
	}
	fmt.Fprintf(w, "From: Buddy Vision <%s>\r\nTo: <%s>\r\nSubject: %s\r\nDate: %s\r\nMessage-ID: <%s@%s>\r\nMIME-Version: 1.0\r\n"+
		"Content-Type: text/plain; charset=utf-8\r\nContent-Transfer-Encoding: 8bit\r\n\r\n"+
		"%s\r\n",
		m.from, to, mime.QEncoding.Encode("utf-8", subject), time.Now().Format(time.RFC1123Z), rand.Text(), m.host, strings.Join(lines, "\r\n"))
	if err := w.Close(); err != nil {
		return err
	}
	return c.Quit()
}

// emailLogin finds the sign-in this browser started with email and has not finished.
func (a *app) emailLogin(w http.ResponseWriter, r *http.Request) *login {
	l, _ := a.loginFromCookie(r)
	a.auth.mu.Lock()
	defer a.auth.mu.Unlock()
	if l == nil || l.provider.ID != "email" || l.user != nil {
		loginPage(w, http.StatusBadRequest, page{Error: "Phiên đăng nhập đã hết hạn. Hãy đăng nhập lại."})
		return nil
	}
	return l
}

func (a *app) sendEmailCode(w http.ResponseWriter, r *http.Request) {
	l := a.emailLogin(w, r)
	if l == nil {
		return
	}
	to, err := checkPrincipal("email", r.FormValue("email"))
	if err != nil {
		loginPage(w, http.StatusBadRequest, page{Error: err.Error(), AskEmail: true})
		return
	}
	n, err := rand.Int(rand.Reader, big.NewInt(100_000_000))
	if err != nil {
		slog.Error("no random code", "err", err)
		loginPage(w, http.StatusInternalServerError, page{Error: "Máy chủ gặp lỗi. Hãy thử lại sau.", AskEmail: true})
		return
	}
	code := fmt.Sprintf("%08d", n) // longer than the authenticator's: anyone may ask for codes and guess, day after day
	member, err := a.store.isMember("email", to)
	if err != nil {
		slog.Error("sign-in failed", "err", err)
	}
	mailed, language := member && a.auth.mayMail(to), languageOf(r)
	a.auth.mu.Lock()
	resent := l.email != ""
	l.email, l.emailCode, l.guesses = to, "", 0
	if mailed {
		l.emailCode = code // only a mailed code can be guessed, and mails are limited
	}
	a.auth.mu.Unlock()
	// The page is the same for a stranger, so nobody can learn who lives here.
	if !member {
		slog.Warn("no code sent: not a member", "provider", "email")
	} else if !mailed {
		slog.Warn("no code sent: too many in a short time", "provider", "email")
	} else {
		go func() {
			defer spoke.Caught()
			if err := a.sendMail(to, code, language); err != nil {
				slog.Error("sign-in code not sent", "err", err)
			}
		}()
	}
	loginPage(w, http.StatusOK, page{MailedTo: to, Resent: resent})
}

func (a *app) checkEmailCode(w http.ResponseWriter, r *http.Request) {
	l := a.emailLogin(w, r)
	if l == nil {
		return
	}
	a.auth.mu.Lock()
	to := l.email
	l.guesses++
	spent := l.guesses > maxMailGuesses
	right := !spent && l.emailCode != "" && subtle.ConstantTimeCompare([]byte(l.emailCode), []byte(strings.ReplaceAll(r.FormValue("code"), " ", ""))) == 1
	if right || spent {
		l.emailCode = "" // works once
	}
	a.auth.mu.Unlock()
	if spent {
		loginPage(w, http.StatusTooManyRequests, page{Error: "Bạn đã nhập sai quá nhiều lần. Hãy xin mã mới.", AskEmail: true})
		return
	}
	if !right {
		loginPage(w, http.StatusUnauthorized, page{Error: "Mã chưa đúng. Hãy nhập mã trong thư mới nhất.", MailedTo: to})
		return
	}
	u, err := a.store.signIn("email", to, to, to)
	if err != nil {
		slog.Warn("sign-in refused", "provider", "email", "err", err)
		loginPage(w, http.StatusForbidden, page{Error: "Quyền truy cập đã thay đổi. Hãy hỏi quản trị viên."})
		return
	}
	a.auth.mu.Lock()
	l.user = &u
	a.auth.mu.Unlock()
	loginPage(w, http.StatusOK, codePage(u, "", l.web))
}
