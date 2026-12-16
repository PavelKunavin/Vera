package httpapi

import (
	"errors"
	"net/http"
	"net/mail"
	"strings"
	"time"

	"github.com/PavelKunavin/Vera/backend/internal/identity"
)

// Password length bounds. The upper bound keeps Argon2id work bounded; the
// lower bound is a minimal sanity check (full password policy is out of scope
// for this stage).
const (
	minPasswordLength = 8
	maxPasswordLength = 128
	maxEmailLength    = 254
)

// registerRequest is the body of POST /auth/register.
type registerRequest struct {
	Email    string `json:"email"`
	Password string `json:"password"`
}

// loginRequest is the body of POST /auth/login.
type loginRequest struct {
	Email    string `json:"email"`
	Password string `json:"password"`
}

// accountResponse is the public view of an account. It never includes the
// password hash or session internals.
type accountResponse struct {
	ID        string `json:"id"`
	Email     string `json:"email"`
	Role      string `json:"role"`
	CreatedAt string `json:"createdAt"`
	UpdatedAt string `json:"updatedAt"`
}

// authResponse is returned by registration and login. The token is only ever
// sent here, in the response to the request that created the session.
type authResponse struct {
	Account   accountResponse `json:"account"`
	Token     string          `json:"token"`
	ExpiresAt string          `json:"expiresAt"`
}

func accountToResponse(a identity.Account) accountResponse {
	return accountResponse{
		ID:        a.ID,
		Email:     a.Email,
		Role:      string(a.Role),
		CreatedAt: a.CreatedAt.UTC().Format(time.RFC3339),
		UpdatedAt: a.UpdatedAt.UTC().Format(time.RFC3339),
	}
}

func (r *Router) handleRegister(w http.ResponseWriter, req *http.Request) {
	var body registerRequest
	if !decodeJSON(w, req, r.logger, &body) {
		return
	}

	email := strings.TrimSpace(body.Email)
	if err := validateEmail(email); err != nil {
		writeError(w, r.logger, http.StatusBadRequest, "invalid_email", err.Error())
		return
	}
	if err := validatePassword(body.Password); err != nil {
		writeError(w, r.logger, http.StatusBadRequest, "invalid_password", err.Error())
		return
	}

	auth, err := r.service.Register(req.Context(), email, body.Password)
	if err != nil {
		if errors.Is(err, identity.ErrEmailTaken) {
			writeError(w, r.logger, http.StatusConflict, "email_taken", "email is already registered")
			return
		}
		r.logger.ErrorContext(req.Context(), "register failed", "error", err)
		writeError(w, r.logger, http.StatusInternalServerError, "internal_error", "internal server error")
		return
	}

	writeJSON(w, r.logger, http.StatusCreated, authToResponse(auth))
}

func (r *Router) handleLogin(w http.ResponseWriter, req *http.Request) {
	var body loginRequest
	if !decodeJSON(w, req, r.logger, &body) {
		return
	}

	// Do not reveal which field was wrong; a single invalid_credentials
	// response covers both unknown email and wrong password.
	auth, err := r.service.Login(req.Context(), body.Email, body.Password)
	if err != nil {
		if errors.Is(err, identity.ErrInvalidCredentials) {
			writeError(w, r.logger, http.StatusUnauthorized, "invalid_credentials", "invalid email or password")
			return
		}
		r.logger.ErrorContext(req.Context(), "login failed", "error", err)
		writeError(w, r.logger, http.StatusInternalServerError, "internal_error", "internal server error")
		return
	}

	writeJSON(w, r.logger, http.StatusOK, authToResponse(auth))
}

func (r *Router) handleLogout(w http.ResponseWriter, req *http.Request) {
	token, ok := bearerToken(req)
	if !ok {
		writeError(w, r.logger, http.StatusUnauthorized, "unauthorized", "missing or malformed bearer token")
		return
	}

	// Logout is idempotent: an unknown or already-revoked token still yields
	// success, so callers can always clear their local state.
	if err := r.service.Logout(req.Context(), token); err != nil {
		r.logger.ErrorContext(req.Context(), "logout failed", "error", err)
		writeError(w, r.logger, http.StatusInternalServerError, "internal_error", "internal server error")
		return
	}

	w.WriteHeader(http.StatusNoContent)
}

func (r *Router) handleMe(w http.ResponseWriter, req *http.Request) {
	token, ok := bearerToken(req)
	if !ok {
		writeError(w, r.logger, http.StatusUnauthorized, "unauthorized", "missing or malformed bearer token")
		return
	}

	account, err := r.service.Authenticate(req.Context(), token)
	if err != nil {
		if errors.Is(err, identity.ErrInvalidToken) {
			writeError(w, r.logger, http.StatusUnauthorized, "unauthorized", "invalid or expired session")
			return
		}
		r.logger.ErrorContext(req.Context(), "authenticate failed", "error", err)
		writeError(w, r.logger, http.StatusInternalServerError, "internal_error", "internal server error")
		return
	}

	writeJSON(w, r.logger, http.StatusOK, accountToResponse(account))
}

// bearerToken extracts the token from an "Authorization: Bearer <token>"
// header. It never logs the token.
func bearerToken(req *http.Request) (string, bool) {
	header := req.Header.Get("Authorization")
	if header == "" {
		return "", false
	}
	const prefix = "Bearer "
	if len(header) <= len(prefix) || !strings.EqualFold(header[:len(prefix)], prefix) {
		return "", false
	}
	token := strings.TrimSpace(header[len(prefix):])
	if token == "" {
		return "", false
	}
	return token, true
}

// validateEmail checks basic email shape and length using net/mail.
func validateEmail(email string) error {
	if email == "" {
		return errors.New("email is required")
	}
	if len(email) > maxEmailLength {
		return errors.New("email is too long")
	}
	addr, err := mail.ParseAddress(email)
	if err != nil || addr.Address != email {
		return errors.New("email is not valid")
	}
	return nil
}

// validatePassword enforces a minimal length policy.
func validatePassword(password string) error {
	if password == "" {
		return errors.New("password is required")
	}
	if len(password) < minPasswordLength {
		return errors.New("password is too short")
	}
	if len(password) > maxPasswordLength {
		return errors.New("password is too long")
	}
	return nil
}

func authToResponse(auth identity.AuthenticatedSession) authResponse {
	return authResponse{
		Account:   accountToResponse(auth.Account),
		Token:     auth.Token,
		ExpiresAt: auth.ExpiresAt.UTC().Format(time.RFC3339),
	}
}
