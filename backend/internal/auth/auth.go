package auth

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"time"

	"github.com/redis/go-redis/v9"
	"golang.org/x/crypto/bcrypt"
)

const (
	CookieName = "va_session"
	sessionTTL = 7 * 24 * time.Hour
)

var ErrNoSession = errors.New("no session")

// Session é o que fica guardado no Redis para um login do painel. OrganizationID é o workspace
// em que o User está agora; trocar de workspace reescreve a sessão.
type Session struct {
	UserID         string `json:"user_id"`
	OrganizationID string `json:"organization_id"`
	Email          string `json:"email"`
	// IssuedAt (Unix, milissegundos) permite invalidar as sessões abertas antes de uma troca de senha.
	IssuedAt int64 `json:"iat,omitempty"`

	// Lidos do banco a cada requisição, nunca gravados na sessão: assim a remoção de um membro ou
	// a mudança de papel vale na hora.
	Role                string `json:"-"`
	Name                string `json:"-"`
	CanCreateWorkspaces bool   `json:"-"`
}

// ValidAfter diz se a sessão continua valendo dada a última troca de senha do User.
func (s Session) ValidAfter(passwordChangedAt *time.Time) bool {
	return passwordChangedAt == nil || s.IssuedAt >= passwordChangedAt.UnixMilli()
}

func HashPassword(pw string) (string, error) {
	b, err := bcrypt.GenerateFromPassword([]byte(pw), bcrypt.DefaultCost)
	return string(b), err
}

func CheckPassword(hash, pw string) bool {
	return bcrypt.CompareHashAndPassword([]byte(hash), []byte(pw)) == nil
}

// Sessions guarda sessões de login do painel no Redis.
type Sessions struct {
	Redis *redis.Client
}

// NewToken gera um token aleatório de 64 caracteres hex.
func NewToken() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

func (s *Sessions) Create(ctx context.Context, sess Session) (string, error) {
	token, err := NewToken()
	if err != nil {
		return "", err
	}
	if sess.IssuedAt == 0 {
		sess.IssuedAt = time.Now().UnixMilli()
	}
	data, _ := json.Marshal(sess)
	if err := s.Redis.Set(ctx, key(token), data, sessionTTL).Err(); err != nil {
		return "", err
	}
	return token, nil
}

// Update regrava a sessão (troca de workspace) mantendo o prazo de validade dela.
func (s *Sessions) Update(ctx context.Context, token string, sess Session) error {
	data, _ := json.Marshal(sess)
	return s.Redis.Set(ctx, key(token), data, redis.KeepTTL).Err()
}

func (s *Sessions) Get(ctx context.Context, token string) (Session, error) {
	var sess Session
	if token == "" {
		return sess, ErrNoSession
	}
	data, err := s.Redis.Get(ctx, key(token)).Bytes()
	if errors.Is(err, redis.Nil) {
		return sess, ErrNoSession
	}
	if err != nil {
		return sess, err
	}
	return sess, json.Unmarshal(data, &sess)
}

func (s *Sessions) Delete(ctx context.Context, token string) error {
	return s.Redis.Del(ctx, key(token)).Err()
}

func key(token string) string { return "session:" + token }

type ctxKey struct{}

func WithSession(ctx context.Context, s Session) context.Context {
	return context.WithValue(ctx, ctxKey{}, s)
}

// FromContext devolve a sessão autenticada; só chame em rotas protegidas (requireAuth, requirePanel, requireAdmin).
func FromContext(ctx context.Context) Session {
	s, _ := ctx.Value(ctxKey{}).(Session)
	return s
}
