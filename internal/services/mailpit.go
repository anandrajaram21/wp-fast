package services

import (
	"context"
	"fmt"
	"net"
	"path/filepath"
	"time"

	"github.com/anandrajaram21/wp-fast/internal/paths"
	"github.com/anandrajaram21/wp-fast/internal/supervisor"
)

// MailpitName is the supervisor key of the shared Mailpit instance.
const MailpitName = "global/mailpit"

// MailpitSpec describes the shared Mailpit process that captures all outgoing site mail.
func MailpitSpec(p paths.Paths, bin string, smtpPort, httpPort int) supervisor.Spec {
	httpAddr := fmt.Sprintf("127.0.0.1:%d", httpPort)
	return supervisor.Spec{
		Name: MailpitName,
		Path: bin,
		Args: []string{
			"--smtp", fmt.Sprintf("127.0.0.1:%d", smtpPort),
			"--listen", httpAddr,
			"--database", filepath.Join(p.MailpitData(), "mailpit.db"),
			"--max", "2000",
			"--smtp-auth-accept-any",
			"--smtp-auth-allow-insecure",
			"--disable-version-check",
		},
		LogPath: filepath.Join(p.Logs(), "mailpit.log"),
		PIDFile: filepath.Join(p.Run(), "mailpit.pid"),
		Ready: func(ctx context.Context) error {
			d := net.Dialer{Timeout: time.Second}
			c, err := d.DialContext(ctx, "tcp", httpAddr)
			if err != nil {
				return err
			}
			return c.Close()
		},
		ReadyTimeout: 15 * time.Second,
	}
}
