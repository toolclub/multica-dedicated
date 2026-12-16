package handler

import (
	"net/http"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/multica-ai/multica/server/internal/auth"
	"github.com/multica-ai/multica/server/internal/ldapauth"
)

// renewRegisteredSession never publishes an LDAP credential before its epoch
// and expiry are recorded. RegisterCredential fences concurrent revocation.
func (h *Handler) renewRegisteredSession(r *http.Request, claims jwt.MapClaims) (string, time.Time, error) {
	token, expiry, err := auth.RenewSessionToken(claims)
	if err != nil {
		return "", time.Time{}, err
	}
	if ldapauth.Only() {
		if h.LDAP == nil {
			return "", time.Time{}, ldapauth.ErrUnavailable
		}
		if err := h.LDAP.RegisterCredential(r.Context(), parseUUID(requestUserID(r)), token, expiry); err != nil {
			return "", time.Time{}, err
		}
	}
	return token, expiry, nil
}

func (h *Handler) renewLDAPCookieSession(w http.ResponseWriter, r *http.Request) {
	if !auth.IsSafeMethod(r.Method) {
		return
	}
	raw, cookie := sessionTokenFromRequest(r)
	if !cookie {
		return
	}
	claims, err := auth.ParseSessionToken(raw)
	if err != nil || !auth.ShouldRenewSession(time.Now(), auth.SessionExpiry(claims)) {
		return
	}
	token, expiry, err := h.renewRegisteredSession(r, claims)
	if err != nil {
		return
	}
	if err := auth.SetAuthCookies(w, token); err != nil {
		return
	}
	if h.CFSigner != nil {
		for _, cookie := range h.CFSigner.SignedCookies(expiry) {
			http.SetCookie(w, cookie)
		}
	}
}
