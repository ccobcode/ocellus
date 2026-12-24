package organization

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/ccobcode/ocellus/internal/journal"
	"github.com/ccobcode/ocellus/internal/pgdb"
	"github.com/ccobcode/ocellus/runtime/httpx"
)

// MCP 令牌格式为 ocm_<令牌 ID>_<64 位十六进制密钥>，库中仅存密钥 SHA-256。
const mcpTokenPrefix = "ocm_"

const maxMCPTokenName = 64

// MCPToken 为外部 MCP 客户端检索所属组织的令牌；明文仅在新建时返回一次。
type MCPToken struct {
	ID             int64     `json:"id"`
	OrganizationID int64     `json:"organization_id"`
	Name           string    `json:"name"`
	CreatedAt      time.Time `json:"created_at"`
}

// Actor 为持该令牌的客户端在流水中的署名 system:mcp:<令牌编号>；令牌删除后，名称见它的删除流水。
func (t MCPToken) Actor() journal.Actor { return journal.System("mcp:" + journal.ID(t.ID)) }

// AuthError 为 MCP 令牌鉴权失败。
type AuthError struct{ Msg, Key string }

func (e AuthError) Error() string { return e.Msg }

func (AuthError) HTTPStatus() int { return http.StatusUnauthorized }

func (e AuthError) ErrorKey() (string, map[string]any) { return e.Key, nil }

var errBadMCPToken = AuthError{Msg: "invalid MCP token", Key: "mcpToken.unauthenticated"}

const mcpTokenCols = `id, organization_id, name, created_at`

func scanMCPToken(scan func(...any) error) (MCPToken, error) {
	var t MCPToken
	err := scan(&t.ID, &t.OrganizationID, &t.Name, &t.CreatedAt)
	return t, err
}

func mcpTokenEntry(t MCPToken, op journal.Op, by journal.Actor) journal.Entry {
	return journal.Entry{OrganizationID: t.OrganizationID, Kind: journal.KindMCPToken, EntityID: journal.ID(t.ID), Op: op, Actor: by,
		Detail: map[string]any{"name": t.Name}}
}

func mcpSecretHash(secret string) string {
	sum := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(sum[:])
}

func (s *Service) ListMCPTokens(ctx context.Context, orgID int64, limit, offset int) (httpx.Page[MCPToken], error) {
	if _, err := s.store.Get(ctx, orgID); err != nil {
		return httpx.Page[MCPToken]{}, err
	}
	var w pgdb.Filter
	w.Add("organization_id = $%d", orgID)
	return pgdb.List(ctx, s.store.db, mcpTokenCols, "mcp_tokens", w, "id DESC", limit, offset, scanMCPToken)
}

// CreateMCPToken 新建组织的 MCP 令牌并一次性返回明文（库中仅存哈希）。
func (s *Service) CreateMCPToken(ctx context.Context, by journal.Actor, orgID int64, name string) (MCPToken, string, error) {
	name = strings.TrimSpace(name)
	if name == "" || utf8.RuneCountInString(name) > maxMCPTokenName {
		return MCPToken{}, "", InvalidError{Msg: "the token name must be 1 to 64 characters", Key: "mcpToken.nameInvalid"}
	}
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return MCPToken{}, "", err
	}
	secret := hex.EncodeToString(raw)
	var item MCPToken
	err := s.journal.InTx(ctx, func(tx *journal.Tx) error {
		if err := lockScope(ctx, tx, orgID); err != nil {
			return err
		}
		var err error
		item, err = scanMCPToken(tx.QueryRowContext(ctx, `
			INSERT INTO mcp_tokens (organization_id, name, token_hash) VALUES ($1, $2, $3)
			RETURNING `+mcpTokenCols, orgID, name, mcpSecretHash(secret)).Scan)
		if err != nil {
			return err
		}
		tx.Record(mcpTokenEntry(item, journal.OpCreated, by))
		return nil
	})
	if err != nil {
		return MCPToken{}, "", err
	}
	return item, mcpTokenPrefix + strconv.FormatInt(item.ID, 10) + "_" + secret, nil
}

// DeleteMCPToken 删除组织的 MCP 令牌，持有它的客户端随即无法访问。
func (s *Service) DeleteMCPToken(ctx context.Context, by journal.Actor, orgID, id int64) error {
	return s.journal.InTx(ctx, func(tx *journal.Tx) error {
		item, err := scanMCPToken(tx.QueryRowContext(ctx, `
			DELETE FROM mcp_tokens WHERE id = $1 AND organization_id = $2
			RETURNING `+mcpTokenCols, id, orgID).Scan)
		if errors.Is(err, sql.ErrNoRows) {
			return NotFoundError{Msg: "MCP token not found", Key: "mcpToken.notFound"}
		}
		if err != nil {
			return err
		}
		tx.Record(mcpTokenEntry(item, journal.OpDeleted, by))
		return nil
	})
}

// AuthenticateMCPToken 校验 MCP 令牌（常数时间比对密钥哈希）并返回该令牌。
func (s *Service) AuthenticateMCPToken(ctx context.Context, token string) (MCPToken, error) {
	rest, ok := strings.CutPrefix(strings.TrimSpace(token), mcpTokenPrefix)
	idText, secret, found := strings.Cut(rest, "_")
	id, err := strconv.ParseInt(idText, 10, 64)
	if !ok || !found || err != nil {
		return MCPToken{}, errBadMCPToken
	}
	var hash string
	row := s.store.db.QueryRowContext(ctx, `SELECT `+mcpTokenCols+`, token_hash FROM mcp_tokens WHERE id = $1`, id)
	item, err := scanMCPToken(func(dest ...any) error { return row.Scan(append(dest, &hash)...) })
	if errors.Is(err, sql.ErrNoRows) {
		return MCPToken{}, errBadMCPToken
	}
	if err != nil {
		return MCPToken{}, err
	}
	if subtle.ConstantTimeCompare([]byte(mcpSecretHash(secret)), []byte(hash)) != 1 {
		return MCPToken{}, errBadMCPToken
	}
	return item, nil
}
