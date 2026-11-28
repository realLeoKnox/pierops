package server

import (
	"fmt"
	"github.com/gin-gonic/gin"
	"net"
	"os"
	"strings"
)

// No proxy headers are trusted by default. An operator may explicitly list
// proxy source IPs/CIDRs. Broad /0 trust is forbidden on the public listener.
func configureTrustedProxies(r *gin.Engine) error {
	var trusted []string
	for _, entry := range strings.Split(os.Getenv("PIEROPS_TRUSTED_PROXIES"), ",") {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		if strings.Contains(entry, "/") {
			_, prefix, err := net.ParseCIDR(entry)
			if err != nil {
				return fmt.Errorf("invalid trusted proxy CIDR")
			}
			ones, _ := prefix.Mask.Size()
			if ones == 0 {
				return fmt.Errorf("trusting all proxy sources is forbidden")
			}
		} else if net.ParseIP(entry) == nil {
			return fmt.Errorf("trusted proxies must be explicit IPs or CIDRs")
		}
		trusted = append(trusted, entry)
	}
	return r.SetTrustedProxies(trusted)
}
