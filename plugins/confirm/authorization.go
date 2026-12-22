package confirm

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/fzxbl/mcp-toolify/runtime"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/redis/go-redis/v9"
)

func (s *Section) registerAuthorization(r *runtime.Registry) error {
	a := &runtime.Authorizations{
		Service: "当前 MCP 服务", Timeout: s.timeout,
		Identify: func(ctx context.Context, _ mcp.Meta) (string, string) {
			subject := runtime.SubjectFromContext(ctx)
			if subject == nil || !s.requesterAllowed(subject.ID) {
				return "", ""
			}
			return subject.Token, subject.ID
		},
		KnownTool: func(name string) bool { _, ok := runtime.LookupTool(name); return ok },
		Log:       func(ctx context.Context, msg string) { r.Logger().Log(ctx, slog.LevelInfo, msg) },
	}
	if addr, configured := os.LookupEnv("MCP_AUTHORIZATION_REDIS_ADDR"); configured {
		prefix := strings.TrimSpace(os.Getenv("MCP_AUTHORIZATION_REDIS_PREFIX"))
		if strings.TrimSpace(addr) == "" || prefix == "" || s.AuthorizationDir != "" {
			return errors.New("授权 Redis 需要非空地址和独立前缀，且不能同时设置 authorization_dir")
		}
		db := redis.NewClient(&redis.Options{
			Addr: strings.TrimSpace(addr), Username: os.Getenv("MCP_AUTHORIZATION_REDIS_USERNAME"),
			Password: os.Getenv("MCP_AUTHORIZATION_REDIS_PASSWORD"), ContextTimeoutEnabled: true,
		})
		r.OnStop(func() { _ = db.Close() })
		a.Load = func(ctx context.Context, key string) ([]byte, error) {
			return db.Get(ctx, prefix+key).Bytes()
		}
		a.Save = func(ctx context.Context, key string, data []byte, ttl time.Duration) error {
			if ttl == 0 {
				return db.Del(ctx, prefix+key).Err()
			}
			return db.Set(ctx, prefix+key, data, ttl).Err()
		}
	} else if dir := s.AuthorizationDir; dir != "" {
		info, err := os.Stat(dir)
		if err != nil {
			return err
		}
		if !info.IsDir() || info.Mode().Perm()&0022 != 0 {
			return errors.New("需要专用目录，且不能允许组或其他用户写入")
		}
		a.Load = func(_ context.Context, key string) ([]byte, error) {
			return os.ReadFile(filepath.Join(dir, key+".json"))
		}
		a.Save = func(_ context.Context, key string, data []byte, ttl time.Duration) error {
			path := filepath.Join(dir, key+".json")
			if ttl == 0 {
				if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
					return err
				}
				return nil
			}
			f, err := os.CreateTemp(dir, ".grant-*")
			if err != nil {
				return err
			}
			defer os.Remove(f.Name())
			_, err = f.Write(data)
			if closeErr := f.Close(); err == nil {
				err = closeErr
			}
			if err != nil {
				return err
			}
			return os.Rename(f.Name(), path)
		}
	}
	s.authorizations = a
	r.Tool(func(server *mcp.Server) {
		runtime.AddTool(server, a.Tool(), a.Request, Name, map[string]string{"capability": "write", "risk": "high", "plugin": Name})
	})
	return nil
}
