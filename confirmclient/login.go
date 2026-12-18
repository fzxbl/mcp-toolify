package confirmclient

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"net/url"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// ElicitURL asks the user to open the cloud provider's login page. An accept
// is only consent to navigate. The caller still has to obtain cloud credentials.
func (d *Delegation) ElicitURL(ctx context.Context, loginURL string) error {
	u, err := url.Parse(loginURL)
	if d == nil || d.LocalUserID() == "" || err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Fragment != "" || len(loginURL) > 4096 {
		return errInvalid
	}
	ctx, stop := context.WithTimeout(ctx, 5*time.Minute)
	defer stop()
	ctx, cancel := context.WithDeadline(ctx, d.Deadline())
	defer cancel()
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		return errRemote
	}
	return elicit(ctx, &mcp.ElicitParams{
		Mode: "url", Message: "请通过云服务商登录页面完成授权",
		URL: loginURL, ElicitationID: hex.EncodeToString(id[:]),
	})
}
