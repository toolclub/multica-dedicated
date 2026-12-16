package ldapauth

import (
	"github.com/go-ldap/ldap/v3"
	"testing"
)

func TestConfigRejectsUnsafeOrIncompleteDirectory(t *testing.T) {
	good := Config{URL: "ldaps://directory.example:636", DirectoryID: "employees", BaseDN: "dc=example", BindDN: "cn=reader,dc=example", BindPassword: "secret", LoginAttribute: "uid", SubjectAttribute: "entryUUID", NameAttribute: "displayName", EmailAttribute: "mail", EnabledFilter: "(employeeStatus=active)"}
	if err := good.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, mutate := range []func(*Config){func(c *Config) { c.URL = "http://directory.example" }, func(c *Config) { c.EnabledFilter = "" }, func(c *Config) { c.SubjectAttribute = "mail" }, func(c *Config) { c.BindPassword = "" }, func(c *Config) { c.LoginAttribute = "uid)(objectClass=*" }} {
		c := good
		mutate(&c)
		if c.Validate() == nil {
			t.Fatalf("accepted unsafe config: %+v", c.URL)
		}
	}
}

func TestProfileRequiresUniqueStableIdentityAndCorporateEmail(t *testing.T) {
	c := Config{SubjectAttribute: "entryUUID", LoginAttribute: "uid", NameAttribute: "displayName", EmailAttribute: "mail"}
	entry := ldap.NewEntry("uid=alice,dc=example", map[string][]string{"entryUUID": {"stable-1"}, "uid": {"alice"}, "displayName": {"Alice"}, "mail": {"ALICE@example.com"}})
	p, err := c.profile(entry)
	if err != nil || p.Email != "alice@example.com" || p.Subject == "" {
		t.Fatalf("profile=%+v err=%v", p, err)
	}
	// Missing and multi-valued required fields must never silently select a person.
	entry = ldap.NewEntry("uid=alice,dc=example", map[string][]string{"entryUUID": {"stable-1"}, "uid": {"alice"}, "displayName": {"Alice"}, "mail": {"alice@example.com", "other@example.com"}})
	if _, err := c.profile(entry); err == nil {
		t.Fatal("accepted ambiguous mail")
	}
	entry = ldap.NewEntry("uid=alice,dc=example", map[string][]string{"uid": {"alice"}, "displayName": {"Alice"}, "mail": {"alice@example.com"}})
	if _, err := c.profile(entry); err == nil {
		t.Fatal("accepted missing stable identity")
	}
}

// Direct Bind deliberately requires no background query identity.
func TestConfigDirectBindWithoutServiceAccount(t *testing.T) {
	for key, value := range map[string]string{
		"LDAP_URL": "ldap://directory.example:389", "LDAP_DIRECTORY_ID": "employees",
		"LDAP_MODE": "direct_bind", "LDAP_DN_TEMPLATE": "cn={username},ou=User,dc=example",
		"LDAP_LOGIN_ATTRIBUTE": "cn", "LDAP_SUBJECT_ATTRIBUTE": "entryUUID",
		"LDAP_NAME_ATTRIBUTE": "displayName", "LDAP_EMAIL_ATTRIBUTE": "mail",
		"LDAP_BASE_DN": "", "LDAP_BIND_DN": "", "LDAP_BIND_PASSWORD": "", "LDAP_ENABLED_FILTER": "",
	} {
		t.Setenv(key, value)
	}
	if _, err := ConfigFromEnv(); err != nil {
		t.Fatal(err)
	}
	for _, template := range []string{"", "cn=fixed,dc=example", "cn={username},ou={username},dc=example", "{username}=alice,dc=example", "cn=prefix-{username},dc=example", "cn={username}+uid=fixed,dc=example"} {
		t.Setenv("LDAP_DN_TEMPLATE", template)
		if _, err := ConfigFromEnv(); err == nil {
			t.Fatalf("accepted invalid DN template: %s", template)
		}
	}
	t.Setenv("LDAP_DN_TEMPLATE", "cn={username},dc=example")
	t.Setenv("LDAP_MODE", "unknown")
	if _, err := ConfigFromEnv(); err == nil {
		t.Fatal("unknown mode accepted")
	}
	t.Setenv("LDAP_MODE", "search")
	if _, err := ConfigFromEnv(); err == nil {
		t.Fatal("search mode accepted missing query credentials")
	}
}
