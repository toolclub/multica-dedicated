package ldapauth

import (
	"context"
	"crypto/tls"
	"encoding/pem"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	ber "github.com/go-asn1-ber/asn1-ber"
	"github.com/go-ldap/ldap/v3"
)

// Plain LDAP must work without a StartTLS-capable server or a CA file.
func TestDirectoryPlainBindSearch(t *testing.T) {
	testDirectoryTransport(t, false, false)
}

func TestDirectoryTLSBindSearchAndCertificateRejection(t *testing.T) {
	testDirectoryTransport(t, true, false)
}

// Both transports support user-first Bind with a base-object profile read.
func TestDirectoryDirectBind(t *testing.T) {
	t.Run("plain", func(t *testing.T) { testDirectoryTransport(t, false, true) })
	t.Run("TLS", func(t *testing.T) { testDirectoryTransport(t, true, true) })
}

// The fixture checks Bind/Search over both transports, independently of service fakes.
func testDirectoryTransport(t *testing.T, useTLS, direct bool) {
	t.Helper()
	certServer := httptest.NewTLSServer(http.NotFoundHandler())
	cert := certServer.TLS.Certificates[0]
	certServer.Close()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	if useTLS {
		listener = tls.NewListener(listener, &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12})
	}
	defer listener.Close()
	var binds atomic.Int32
	var lastBindDN atomic.Value
	serve := func(conn net.Conn) {
		defer conn.Close()
		boundUser := false
		for {
			request, e := ber.ReadPacket(conn)
			if e != nil {
				return
			}
			id := request.Children[0].Value.(int64)
			op := request.Children[1]
			send := func(payload *ber.Packet) {
				message := ber.NewSequence("message")
				message.AppendChild(ber.NewInteger(ber.ClassUniversal, ber.TypePrimitive, ber.TagInteger, id, "id"))
				message.AppendChild(payload)
				_, _ = conn.Write(message.Bytes())
			}
			result := func(tag ber.Tag, code int) {
				p := ber.Encode(ber.ClassApplication, ber.TypeConstructed, tag, nil, "result")
				p.AppendChild(ber.NewInteger(ber.ClassUniversal, ber.TypePrimitive, ber.TagEnumerated, code, "code"))
				for range 2 {
					p.AppendChild(ber.NewString(ber.ClassUniversal, ber.TypePrimitive, ber.TagOctetString, "", ""))
				}
				send(p)
			}
			switch op.Tag {
			case 0:
				binds.Add(1)
				dn := op.Children[1].Data.String()
				lastBindDN.Store(dn)
				password := op.Children[2].Data.String()
				boundUser = dn == "uid=alice,dc=example" && password == "employee-test"
				if (dn == "cn=reader,dc=example" && password == "reader-test") || (dn == "uid=alice,dc=example" && password == "employee-test") {
					result(1, 0)
				} else {
					result(1, 49)
				}
			case 3:
				filter, e := ldap.DecompileFilter(op.Children[6])
				matches := filter == "(&(uid=alice)(employeeStatus=active))" || filter == "(&(entryUUID=12345678-1234-1234-1234-123456789abc)(employeeStatus=active))"
				if direct {
					matches = boundUser && filter == "(objectClass=*)" && op.Children[0].Data.String() == "uid=alice,dc=example" && op.Children[1].Value == int64(ldap.ScopeBaseObject)
				}
				if e == nil && matches {
					entry := ber.Encode(ber.ClassApplication, ber.TypeConstructed, 4, nil, "entry")
					entry.AppendChild(ber.NewString(ber.ClassUniversal, ber.TypePrimitive, ber.TagOctetString, "uid=alice,dc=example", "dn"))
					attrs := ber.NewSequence("attributes")
					for name, value := range map[string]string{"entryUUID": "12345678-1234-1234-1234-123456789abc", "uid": "alice", "displayName": "Alice", "mail": "alice@example.com"} {
						a := ber.NewSequence("attribute")
						a.AppendChild(ber.NewString(ber.ClassUniversal, ber.TypePrimitive, ber.TagOctetString, name, "name"))
						values := ber.Encode(ber.ClassUniversal, ber.TypeConstructed, ber.TagSet, nil, "values")
						values.AppendChild(ber.NewString(ber.ClassUniversal, ber.TypePrimitive, ber.TagOctetString, value, "value"))
						a.AppendChild(values)
						attrs.AppendChild(a)
					}
					entry.AppendChild(attrs)
					send(entry)
				}
				result(5, 0)
			default:
				return
			}
		}
	}
	go func() {
		for {
			c, e := listener.Accept()
			if e != nil {
				return
			}
			go serve(c)
		}
	}()
	ca := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert.Certificate[0]}), 0600); err != nil {
		t.Fatal(err)
	}
	cfg := Config{URL: "ldaps://" + listener.Addr().String(), DirectoryID: "test", BaseDN: "dc=example", BindDN: "cn=reader,dc=example", BindPassword: "reader-test", CAFile: ca, LoginAttribute: "uid", SubjectAttribute: "entryUUID", NameAttribute: "displayName", EmailAttribute: "mail", EnabledFilter: "(employeeStatus=active)"}
	if !useTLS {
		cfg.URL = "ldap://" + listener.Addr().String()
		cfg.CAFile = ""
	}
	if direct {
		cfg.Mode, cfg.DNTemplate = "direct_bind", "uid={username},dc=example"
		cfg.BaseDN, cfg.BindDN, cfg.BindPassword, cfg.EnabledFilter = "", "", "", ""
	}
	client, err := NewClient(cfg)
	if err != nil {
		t.Fatal(err)
	}
	p, err := client.Authenticate(context.Background(), "alice", "employee-test")
	if err != nil || p.Email != "alice@example.com" {
		t.Fatalf("profile=%+v error=%v", p, err)
	}
	if direct {
		if binds.Load() != 1 {
			t.Fatal("direct login must send exactly one employee Bind")
		}
		if _, err := client.Lookup(context.Background(), p.Subject); !errors.Is(err, ErrUnavailable) {
			t.Fatal("direct mode must not fabricate a live directory lookup")
		}
		if _, err := client.Authenticate(context.Background(), "alice,dc=evil", "employee-test"); !errors.Is(err, ErrCredentials) {
			t.Fatalf("DN injection accepted: %v", err)
		}
		parsed, err := ldap.ParseDN(lastBindDN.Load().(string))
		if err != nil || len(parsed.RDNs) != 2 || len(parsed.RDNs[0].Attributes) != 1 || parsed.RDNs[0].Attributes[0].Value != "alice,dc=evil" {
			t.Fatalf("username changed DN structure: %s", lastBindDN.Load())
		}
	} else {
		if found, err := client.Lookup(context.Background(), p.Subject); err != nil || found != p {
			t.Fatalf("lookup=%+v error=%v", found, err)
		}
	}
	if _, err = client.Authenticate(context.Background(), "alice", "wrong"); !errors.Is(err, ErrCredentials) {
		t.Fatal(err)
	}
	if _, err = client.Authenticate(context.Background(), "alice)(uid=*)", "employee-test"); !errors.Is(err, ErrCredentials) {
		t.Fatalf("filter injection accepted: %v", err)
	}
	if !useTLS {
		// CA paths are irrelevant to the explicitly selected plain transport.
		cfg.CAFile = filepath.Join(t.TempDir(), "absent.pem")
		plain, err := NewClient(cfg)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := plain.Authenticate(context.Background(), "alice", "employee-test"); err != nil {
			t.Fatal(err)
		}
		return
	}
	before := binds.Load()
	cfg.CAFile = ""
	untrusted, err := NewClient(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = untrusted.Authenticate(context.Background(), "alice", "employee-test"); !errors.Is(err, ErrUnavailable) {
		t.Fatal(err)
	}
	if binds.Load() != before {
		t.Fatal("password sent before trusted TLS")
	}
}
