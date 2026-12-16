// Package ldapauth owns the independent directory identity boundary.
package ldapauth

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/mail"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/go-ldap/ldap/v3"
)

var (
	ErrCredentials = errors.New("invalid LDAP credentials")
	ErrDisabled    = errors.New("LDAP account disabled or missing")
	ErrUnavailable = errors.New("LDAP identity verification unavailable")
	ErrProfile     = errors.New("LDAP identity attributes missing or ambiguous")
	ErrConflict    = errors.New("LDAP identity or email conflicts with an existing account")
	ErrRevoked     = errors.New("LDAP authorization revoked; sign in again")
)

const OperationTimeout = 3 * time.Second
const MonitorInterval = 5 * time.Second
const ExecutionTTL = 15 * time.Second

// Search mode requires an explicit enabled predicate. Direct Bind validates
// identity only at login and does not provide background directory checks.
type Config struct {
	Mode, DNTemplate                                                               string
	URL, DirectoryID, BaseDN, BindDN, BindPassword, CAFile                         string
	LoginAttribute, SubjectAttribute, NameAttribute, EmailAttribute, EnabledFilter string
}

func Only() bool { return strings.EqualFold(strings.TrimSpace(os.Getenv("AUTH_PROVIDER")), "ldap") }

func ConfigFromEnv() (Config, error) {
	c := Config{URL: os.Getenv("LDAP_URL"), DirectoryID: os.Getenv("LDAP_DIRECTORY_ID"), BaseDN: os.Getenv("LDAP_BASE_DN"), BindDN: os.Getenv("LDAP_BIND_DN"), BindPassword: os.Getenv("LDAP_BIND_PASSWORD"), CAFile: os.Getenv("LDAP_CA_FILE"), LoginAttribute: os.Getenv("LDAP_LOGIN_ATTRIBUTE"), SubjectAttribute: os.Getenv("LDAP_SUBJECT_ATTRIBUTE"), NameAttribute: os.Getenv("LDAP_NAME_ATTRIBUTE"), EmailAttribute: os.Getenv("LDAP_EMAIL_ATTRIBUTE"), EnabledFilter: os.Getenv("LDAP_ENABLED_FILTER")}
	c.Mode, c.DNTemplate = os.Getenv("LDAP_MODE"), os.Getenv("LDAP_DN_TEMPLATE")
	return c, c.Validate()
}

func (c Config) DirectBind() bool { return c.Mode == "direct_bind" }

func (c Config) Validate() error {
	u, err := url.Parse(c.URL)
	if err != nil || u.Hostname() == "" || (u.Scheme != "ldap" && u.Scheme != "ldaps") || u.User != nil || u.RawQuery != "" || (u.Path != "" && u.Path != "/") {
		return errors.New("LDAP_URL must be an LDAP/LDAPS host URL without credentials or query")
	}
	if c.Mode != "" && c.Mode != "search" && !c.DirectBind() {
		return errors.New("LDAP_MODE must be search or direct_bind")
	}
	if c.DirectoryID == "" {
		return errors.New("LDAP_DIRECTORY_ID is required")
	}
	attr := regexp.MustCompile(`^[A-Za-z][A-Za-z0-9-]*$`)
	for _, v := range []string{c.LoginAttribute, c.SubjectAttribute, c.NameAttribute, c.EmailAttribute} {
		if !attr.MatchString(v) {
			return errors.New("LDAP attribute names must be explicit attribute identifiers")
		}
	}
	if !strings.EqualFold(c.SubjectAttribute, "entryUUID") && !strings.EqualFold(c.SubjectAttribute, "objectGUID") {
		return errors.New("LDAP_SUBJECT_ATTRIBUTE must be entryUUID or objectGUID")
	}
	if c.DirectBind() {
		// Only a complete first-RDN value can be substituted, never DN structure.
		if strings.Count(c.DNTemplate, "{username}") != 1 || !regexp.MustCompile(`^[A-Za-z][A-Za-z0-9-]*=\{username\},`).MatchString(c.DNTemplate) {
			return errors.New("LDAP_DN_TEMPLATE must start with attribute={username}, followed by a fixed base DN")
		}
		dn, err := ldap.ParseDN(strings.Replace(c.DNTemplate, "{username}", "employee", 1))
		if err != nil || len(dn.RDNs) < 2 || len(dn.RDNs[0].Attributes) != 1 {
			return errors.New("invalid LDAP_DN_TEMPLATE")
		}
		return nil
	}
	if c.BaseDN == "" || c.BindDN == "" || c.BindPassword == "" {
		return errors.New("LDAP search base and read-only bind credentials are required")
	}
	if c.EnabledFilter == "" || c.EnabledFilter == "(objectClass=*)" {
		return errors.New("LDAP_ENABLED_FILTER must identify enabled employee accounts")
	}
	if _, err := ldap.CompileFilter(c.EnabledFilter); err != nil {
		return errors.New("invalid LDAP_ENABLED_FILTER")
	}
	return nil
}

type Profile struct{ Subject, Login, Name, Email string }
type Directory interface {
	Authenticate(context.Context, string, string) (Profile, error)
	Lookup(context.Context, string) (Profile, error)
}

type Client struct {
	cfg Config
	tls *tls.Config
}

func NewClient(c Config) (*Client, error) {
	if err := c.Validate(); err != nil {
		return nil, err
	}
	u, _ := url.Parse(c.URL)
	// Plain LDAP follows the configured transport; it needs no TLS or CA file.
	if u.Scheme == "ldap" {
		return &Client{cfg: c}, nil
	}
	tc := &tls.Config{MinVersion: tls.VersionTLS12, ServerName: u.Hostname()}
	if c.CAFile != "" {
		pem, err := os.ReadFile(c.CAFile)
		if err != nil {
			return nil, err
		}
		roots, err := x509.SystemCertPool()
		if err != nil {
			roots = x509.NewCertPool()
		}
		if !roots.AppendCertsFromPEM(pem) {
			return nil, errors.New("LDAP_CA_FILE contains no certificates")
		}
		tc.RootCAs = roots
	}
	return &Client{cfg: c, tls: tc}, nil
}

// connect uses plain Bind for ldap:// and verified TLS for ldaps://.
// A failed LDAPS connection is never retried over plaintext.
func (c *Client) connect(ctx context.Context) (*ldap.Conn, func(), error) {
	if ctx.Err() != nil {
		return nil, func() {}, ErrUnavailable
	}
	opts := []ldap.DialOpt{ldap.DialWithDialer(&net.Dialer{Timeout: OperationTimeout})}
	if c.tls != nil {
		opts = append(opts, ldap.DialWithTLSConfig(c.tls.Clone()))
	}
	conn, err := ldap.DialURL(c.cfg.URL, opts...)
	if err != nil {
		return nil, func() {}, ErrUnavailable
	}
	conn.SetTimeout(OperationTimeout)
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	cleanup := func() { stop(); _ = conn.Close() }
	if !c.cfg.DirectBind() {
		if err = conn.Bind(c.cfg.BindDN, c.cfg.BindPassword); err != nil {
			cleanup()
			return nil, func() {}, ErrUnavailable
		}
	}
	return conn, cleanup, nil
}

func (c *Client) search(conn *ldap.Conn, filter string) (*ldap.Entry, error) {
	return c.searchAt(conn, c.cfg.BaseDN, ldap.ScopeWholeSubtree, filter)
}

func (c *Client) searchAt(conn *ldap.Conn, base string, scope int, filter string) (*ldap.Entry, error) {
	req := ldap.NewSearchRequest(base, scope, ldap.NeverDerefAliases, 2, 3, false, filter, []string{c.cfg.SubjectAttribute, c.cfg.LoginAttribute, c.cfg.NameAttribute, c.cfg.EmailAttribute}, nil)
	res, err := conn.Search(req)
	if ldap.IsErrorWithCode(err, ldap.LDAPResultSizeLimitExceeded) {
		return nil, ErrProfile
	}
	if err != nil {
		return nil, ErrUnavailable
	}
	if len(res.Referrals) > 0 {
		return nil, ErrProfile
	}
	if len(res.Entries) == 0 {
		return nil, ErrDisabled
	}
	if len(res.Entries) != 1 {
		return nil, ErrProfile
	}
	return res.Entries[0], nil
}

func (c *Client) Authenticate(ctx context.Context, login, password string) (Profile, error) {
	if strings.TrimSpace(login) == "" || password == "" || len(login) > 256 || len(password) > 4096 {
		return Profile{}, ErrCredentials
	}
	ctx, cancel := context.WithTimeout(ctx, OperationTimeout)
	defer cancel()
	conn, close, err := c.connect(ctx)
	if err != nil {
		return Profile{}, err
	}
	defer close()
	if c.cfg.DirectBind() {
		return c.authenticateDirect(conn, strings.TrimSpace(login), password)
	}
	entry, err := c.search(conn, fmt.Sprintf("(&(%s=%s)%s)", c.cfg.LoginAttribute, ldap.EscapeFilter(strings.TrimSpace(login)), c.cfg.EnabledFilter))
	if err != nil {
		if errors.Is(err, ErrDisabled) {
			err = ErrCredentials
		}
		return Profile{}, err
	}
	p, err := c.cfg.profile(entry)
	if err != nil {
		return Profile{}, err
	}
	if err = conn.Bind(entry.DN, password); err != nil {
		if ldap.IsErrorWithCode(err, ldap.LDAPResultInvalidCredentials) {
			return Profile{}, ErrCredentials
		}
		return Profile{}, ErrUnavailable
	}
	return p, nil
}

// authenticateDirect retains the password only for the current Bind and reads
// the authenticated entry itself, including its immutable directory identity.
func (c *Client) authenticateDirect(conn *ldap.Conn, login, password string) (Profile, error) {
	dn := strings.Replace(c.cfg.DNTemplate, "{username}", ldap.EscapeDN(login), 1)
	if err := conn.Bind(dn, password); err != nil {
		if ldap.IsErrorWithCode(err, ldap.LDAPResultInvalidCredentials) {
			return Profile{}, ErrCredentials
		}
		return Profile{}, ErrUnavailable
	}
	entry, err := c.searchAt(conn, dn, ldap.ScopeBaseObject, "(objectClass=*)")
	if err != nil {
		return Profile{}, err
	}
	want, err := ldap.ParseDN(dn)
	if err != nil {
		return Profile{}, ErrProfile
	}
	got, err := ldap.ParseDN(entry.DN)
	if err != nil || !want.EqualFold(got) {
		return Profile{}, ErrProfile
	}
	return c.cfg.profile(entry)
}

func (c *Client) Lookup(ctx context.Context, subject string) (Profile, error) {
	if c.cfg.DirectBind() {
		return Profile{}, ErrUnavailable
	}
	raw, err := hex.DecodeString(subject)
	if err != nil || len(raw) == 0 {
		return Profile{}, ErrProfile
	}
	ctx, cancel := context.WithTimeout(ctx, OperationTimeout)
	defer cancel()
	conn, close, err := c.connect(ctx)
	if err != nil {
		return Profile{}, err
	}
	defer close()
	// Every octet is escaped, preserving binary AD objectGUID values exactly.
	var escaped strings.Builder
	for _, b := range raw {
		fmt.Fprintf(&escaped, "\\%02x", b)
	}
	entry, err := c.search(conn, fmt.Sprintf("(&(%s=%s)%s)", c.cfg.SubjectAttribute, escaped.String(), c.cfg.EnabledFilter))
	if err != nil {
		return Profile{}, err
	}
	return c.cfg.profile(entry)
}

func (c Config) profile(entry *ldap.Entry) (Profile, error) {
	single := func(attr string) (string, error) {
		values := entry.GetEqualFoldAttributeValues(attr)
		if len(values) != 1 || strings.TrimSpace(values[0]) == "" || strings.ContainsRune(values[0], 0) {
			return "", ErrProfile
		}
		return strings.TrimSpace(values[0]), nil
	}
	raw := entry.GetEqualFoldRawAttributeValues(c.SubjectAttribute)
	if len(raw) != 1 || len(raw[0]) == 0 {
		return Profile{}, ErrProfile
	}
	login, err := single(c.LoginAttribute)
	if err != nil {
		return Profile{}, err
	}
	name, err := single(c.NameAttribute)
	if err != nil {
		return Profile{}, err
	}
	email, err := single(c.EmailAttribute)
	if err != nil {
		return Profile{}, err
	}
	email = strings.ToLower(email)
	parsed, err := mail.ParseAddress(email)
	if err != nil || parsed.Address != email || !strings.Contains(email, "@") {
		return Profile{}, ErrProfile
	}
	return Profile{Subject: hex.EncodeToString(raw[0]), Login: login, Name: name, Email: email}, nil
}
