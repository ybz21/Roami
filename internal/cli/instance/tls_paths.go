package instance

import (
	"cmp"
	"path/filepath"

	"github.com/ybz21/Roami/internal/envcfg"
)

func TLSCertPath(explicit string) string {
	return cmp.Or(explicit,
		envcfg.First("ROAMI_WEB_TLS_CERT", "ROAM_WEB_TLS_CERT", "TTMUX_WEB_TLS_CERT"),
		filepath.Join(DataDir(), "tls", "cert.pem"))
}

func TLSCAPath(certPath string) string {
	return filepath.Join(filepath.Dir(certPath), "ca-cert.pem")
}
