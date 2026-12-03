package instance

import (
	"cmp"
	"os"
	"path/filepath"
)

func TLSCertPath(explicit string) string {
	return cmp.Or(explicit,
		os.Getenv("ROAM_WEB_TLS_CERT"), os.Getenv("ROAMI_WEB_TLS_CERT"), os.Getenv("TTMUX_WEB_TLS_CERT"),
		filepath.Join(DataDir(), "tls", "cert.pem"))
}

func TLSCAPath(certPath string) string {
	return filepath.Join(filepath.Dir(certPath), "ca-cert.pem")
}
