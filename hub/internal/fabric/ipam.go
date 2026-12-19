// Package fabric implements PierOps Fabric P8 foundation services on the Hub:
// transactional IPv4 IPAM, CIDR overlap detection, managed interface/route-table
// validation, and revision CAS.
package fabric

import (
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/komari-monitor/komari/database/dbcore"
	"github.com/komari-monitor/komari/database/models"
	v2 "github.com/komari-monitor/komari/protocol/v2"
	"gorm.io/gorm"
)

const (
	MinRouteTable     = 51800
	MaxRouteTable     = 51899
	DefaultRouteTable = 51820
	DefaultListenPort = 51820
	RoleHub           = "hub"
	RoleSpoke         = "spoke"
)

var (
	ErrInvalidNetwork   = errors.New("invalid fabric network configuration")
	ErrCIDROverlap      = errors.New("network CIDR overlaps with an existing fabric network")
	ErrPoolExhausted    = errors.New("network IP pool exhausted")
	ErrIPInUse          = errors.New("requested IP is already allocated")
	ErrAlreadyAllocated = errors.New("node already has a different IP allocated in this network")
	ErrRevisionConflict = errors.New("network revision conflict (stale plan)")
	ErrNotFound         = errors.New("fabric network or allocation not found")

	validNetworkName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)
	validIfaceName   = regexp.MustCompile(`^pf[0-9]{1,2}$`)

	allowedPrivateRanges = []netip.Prefix{
		netip.MustParsePrefix("10.0.0.0/8"),
		netip.MustParsePrefix("172.16.0.0/12"),
		netip.MustParsePrefix("192.168.0.0/16"),
		netip.MustParsePrefix("100.64.0.0/10"), // RFC 6598 CGNAT
	}
)

// FabricNetwork represents a managed PierOps Fabric overlay network.
type FabricNetwork struct {
	ID            uint      `gorm:"primaryKey" json:"id"`
	Name          string    `gorm:"type:varchar(64);uniqueIndex;not null" json:"name"`
	CIDR          string    `gorm:"type:varchar(32);not null" json:"cidr"`
	InterfaceName string    `gorm:"type:varchar(16);uniqueIndex;not null" json:"interface_name"`
	RouteTable    int       `gorm:"uniqueIndex;not null" json:"route_table"`
	Revision      int64     `gorm:"not null;default:1" json:"revision"`
	CreatedAt     time.Time `json:"created_at"`
	UpdatedAt     time.Time `json:"updated_at"`
}

// FabricAllocation binds one node UUID to one unique IPv4 address in a network.
type FabricAllocation struct {
	ID         uint      `gorm:"primaryKey" json:"id"`
	NetworkID  uint      `gorm:"uniqueIndex:idx_fab_net_node;uniqueIndex:idx_fab_net_ip;not null" json:"network_id"`
	NodeUUID   string    `gorm:"type:varchar(64);uniqueIndex:idx_fab_net_node;not null" json:"node_uuid"`
	Address    string    `gorm:"type:varchar(32);uniqueIndex:idx_fab_net_ip;not null" json:"address"`
	Role       string    `gorm:"type:varchar(16);not null;default:'spoke'" json:"role"`
	ListenPort int       `gorm:"not null;default:51820" json:"listen_port"`
	PublicKey  string    `gorm:"type:varchar(64)" json:"public_key,omitempty"`
	Endpoint   string    `gorm:"type:varchar(128)" json:"endpoint,omitempty"`
	CreatedAt  time.Time `json:"created_at"`
	UpdatedAt  time.Time `json:"updated_at"`
}

// Released addresses remain quarantined: an offline peer may still hold its
// old routes/ACLs until every surviving node has received a new plan.
type FabricReleasedAddress struct {
	Fingerprint string `gorm:"type:varchar(64)" json:"-"`
	ID          uint   `gorm:"primaryKey"`
	NetworkID   uint   `gorm:"uniqueIndex:idx_fab_released_ip;not null"`
	Address     string `gorm:"type:varchar(32);uniqueIndex:idx_fab_released_ip;not null"`
}

// Store serializes IPAM mutations and revision CAS on top of SQLite/GORM.
type Store struct {
	db *gorm.DB
	mu sync.Mutex
}

var (
	defaultStoreMu sync.Mutex
	defaultStore   *Store
)

// Default returns the process-wide Fabric store backed by the Hub database.
func Default() (*Store, error) {
	defaultStoreMu.Lock()
	defer defaultStoreMu.Unlock()
	if defaultStore != nil {
		return defaultStore, nil
	}
	s, err := NewStore(dbcore.GetDBInstance())
	if err != nil {
		return nil, err
	}
	defaultStore = s
	return defaultStore, nil
}

// NewStore creates a Fabric IPAM store and ensures its tables exist.
func NewStore(db *gorm.DB) (*Store, error) {
	if db == nil {
		return nil, errors.New("nil database")
	}
	if err := db.AutoMigrate(&FabricNetwork{}, &FabricAllocation{}, &FabricReleasedAddress{}, &FabricACLRule{}, &FabricPlanRun{}, &FabricPlanNodeRun{}, &FabricSnapshot{}, &FabricAlertCursor{}, &FabricAlert{}, &PatrolPlan{}, &PatrolRun{}, &NoticePolicy{}, &AlertNotice{}); err != nil {
		return nil, err
	}
	return &Store{db: db}, nil
}

// ValidateNetworkCIDR enforces private IPv4 CIDRs (/16 to /29) and rejects
// default routes, loopback, link-local, multicast, or public ranges.
func ValidateNetworkCIDR(raw string) (netip.Prefix, error) {
	prefix, err := netip.ParsePrefix(strings.TrimSpace(raw))
	if err != nil {
		return netip.Prefix{}, fmt.Errorf("%w: invalid CIDR", ErrInvalidNetwork)
	}
	prefix = prefix.Masked()
	if !prefix.Addr().Is4() {
		return netip.Prefix{}, fmt.Errorf("%w: P8 foundation supports IPv4 CIDRs only", ErrInvalidNetwork)
	}
	if prefix.Bits() < 16 || prefix.Bits() > 29 {
		return netip.Prefix{}, fmt.Errorf("%w: prefix length must be between /16 and /29", ErrInvalidNetwork)
	}
	inPrivate := false
	for _, allowed := range allowedPrivateRanges {
		if allowed.Contains(prefix.Addr()) && prefix.Bits() >= allowed.Bits() {
			inPrivate = true
			break
		}
	}
	if !inPrivate {
		return netip.Prefix{}, fmt.Errorf("%w: CIDR must be within RFC1918 or 100.64.0.0/10 private space", ErrInvalidNetwork)
	}
	return prefix, nil
}

// ValidateInterfaceName ensures only dedicated PierOps Fabric interface names
// (`pf0`..`pf99`) are managed, never touching existing `wg0` or host NICs.
func ValidateInterfaceName(name string) error {
	if !validIfaceName.MatchString(strings.TrimSpace(name)) {
		return fmt.Errorf("%w: interface name must match pf0..pf99", ErrInvalidNetwork)
	}
	return nil
}

// ValidateRouteTable restricts routing tables to the dedicated Fabric range.
func ValidateRouteTable(table int) error {
	if table < MinRouteTable || table > MaxRouteTable {
		return fmt.Errorf("%w: route table must be within %d..%d", ErrInvalidNetwork, MinRouteTable, MaxRouteTable)
	}
	return nil
}

// ValidateWireGuardPublicKey checks that a string is a 32-byte base64 WG key.
func ValidateWireGuardPublicKey(key string) error {
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(key))
	if err != nil || len(raw) != 32 {
		return errors.New("invalid WireGuard public key")
	}
	return nil
}

func (s *Store) CreateNetwork(name, rawCIDR, ifaceName string, routeTable int) (*FabricNetwork, error) {
	name = strings.TrimSpace(name)
	ifaceName = strings.TrimSpace(ifaceName)
	if !validNetworkName.MatchString(name) {
		return nil, fmt.Errorf("%w: name must match [a-z0-9][a-z0-9-]{0,31}", ErrInvalidNetwork)
	}
	prefix, err := ValidateNetworkCIDR(rawCIDR)
	if err != nil {
		return nil, err
	}
	if ifaceName == "" {
		ifaceName = "pf0"
	}
	if err := ValidateInterfaceName(ifaceName); err != nil {
		return nil, err
	}
	if routeTable == 0 {
		routeTable = DefaultRouteTable
	}
	if err := ValidateRouteTable(routeTable); err != nil {
		return nil, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	var created FabricNetwork
	err = s.db.Transaction(func(tx *gorm.DB) error {
		var existing []FabricNetwork
		if err := tx.Find(&existing).Error; err != nil {
			return err
		}
		for _, netItem := range existing {
			other, parseErr := netip.ParsePrefix(netItem.CIDR)
			if parseErr == nil && other.Overlaps(prefix) {
				return fmt.Errorf("%w: overlaps with %s (%s)", ErrCIDROverlap, netItem.Name, netItem.CIDR)
			}
		}
		now := time.Now().UTC()
		created = FabricNetwork{
			Name:          name,
			CIDR:          prefix.String(),
			InterfaceName: ifaceName,
			RouteTable:    routeTable,
			Revision:      1,
			CreatedAt:     now,
			UpdatedAt:     now,
		}
		return tx.Create(&created).Error
	})
	if err != nil {
		return nil, err
	}
	return &created, nil
}

func (s *Store) ListNetworks() ([]FabricNetwork, error) {
	var nets []FabricNetwork
	if err := s.db.Order("id asc").Find(&nets).Error; err != nil {
		return nil, err
	}
	return nets, nil
}

func (s *Store) GetNetwork(networkID uint) (*FabricNetwork, error) {
	var netItem FabricNetwork
	if err := s.db.First(&netItem, networkID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return &netItem, nil
}

func (s *Store) ListAllocations(networkID uint) ([]FabricAllocation, error) {
	var list []FabricAllocation
	if err := s.db.Where("network_id = ?", networkID).Order("id asc").Find(&list).Error; err != nil {
		return nil, err
	}
	return list, nil
}

// AllocateNodeIP assigns a unique IPv4 host address to nodeUUID inside networkID.
// Concurrent calls are serialized and idempotent for the same (networkID, nodeUUID).
func (s *Store) AllocateNodeIP(networkID uint, nodeUUID, preferredIP string) (*FabricAllocation, error) {
	nodeUUID = strings.TrimSpace(nodeUUID)
	preferredIP = strings.TrimSpace(preferredIP)
	if nodeUUID == "" {
		return nil, fmt.Errorf("%w: node_uuid is required", ErrInvalidNetwork)
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	var result FabricAllocation
	err := s.db.Transaction(func(tx *gorm.DB) error {
		var netItem FabricNetwork
		if err := tx.First(&netItem, networkID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrNotFound
			}
			return err
		}
		prefix, err := netip.ParsePrefix(netItem.CIDR)
		if err != nil {
			return err
		}

		// Idempotent check for existing allocation.
		var existing FabricAllocation
		if err := tx.Where("network_id = ? AND node_uuid = ?", networkID, nodeUUID).First(&existing).Error; err == nil {
			if preferredIP != "" && existing.Address != preferredIP {
				return ErrAlreadyAllocated
			}
			result = existing
			return nil
		} else if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}

		var allocated []FabricAllocation
		if err := tx.Where("network_id = ?", networkID).Find(&allocated).Error; err != nil {
			return err
		}
		used := make(map[string]struct{}, len(allocated))
		for _, a := range allocated {
			used[a.Address] = struct{}{}
		}
		var released []FabricReleasedAddress
		if err := tx.Where("network_id = ?", networkID).Find(&released).Error; err != nil {
			return err
		}
		for _, a := range released {
			used[a.Address] = struct{}{}
		}

		firstHost, lastHost := usableHostRange(prefix)
		var chosen netip.Addr
		if preferredIP != "" {
			parsed, parseErr := netip.ParseAddr(preferredIP)
			if parseErr != nil || !parsed.Is4() {
				return fmt.Errorf("%w: invalid preferred IPv4 address", ErrInvalidNetwork)
			}
			v := addrToUint32(parsed)
			if v < firstHost || v > lastHost {
				return fmt.Errorf("%w: preferred IP outside usable network host range", ErrInvalidNetwork)
			}
			if _, taken := used[parsed.String()]; taken {
				return ErrIPInUse
			}
			chosen = parsed
		} else {
			found := false
			for cur := firstHost; cur <= lastHost; cur++ {
				cand := uint32ToAddr(cur)
				if _, taken := used[cand.String()]; !taken {
					chosen = cand
					found = true
					break
				}
			}
			if !found {
				return ErrPoolExhausted
			}
		}

		now := time.Now().UTC()
		result = FabricAllocation{
			NetworkID:  networkID,
			NodeUUID:   nodeUUID,
			Address:    chosen.String(),
			Role:       RoleSpoke,
			ListenPort: DefaultListenPort,
			CreatedAt:  now,
			UpdatedAt:  now,
		}
		if err := tx.Create(&result).Error; err != nil {
			return err
		}
		return tx.Model(&FabricNetwork{}).
			Where("id = ?", networkID).
			Updates(map[string]any{"revision": gorm.Expr("revision + 1"), "updated_at": now}).Error
	})
	if err != nil {
		return nil, err
	}
	return &result, nil
}

func (s *Store) ReleaseNodeIP(networkID uint, nodeUUID string) error {
	return s.releaseNodeIP(networkID, nodeUUID, 0, "")
}

func (s *Store) ReleaseNodeIPReviewed(networkID uint, nodeUUID string, revision int64, actor string) error {
	if revision <= 0 || actor == "" {
		return ErrInvalidNetwork
	}
	return s.releaseNodeIP(networkID, nodeUUID, revision, actor)
}

func (s *Store) releaseNodeIP(networkID uint, nodeUUID string, revision int64, actor string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.db.Transaction(func(tx *gorm.DB) error {
		var network FabricNetwork
		if err := tx.First(&network, networkID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrNotFound
			}
			return err
		}
		if revision > 0 && revision != network.Revision {
			return ErrRevisionConflict
		}
		var member FabricAllocation
		if err := tx.Where("network_id = ? AND node_uuid = ?", networkID, strings.TrimSpace(nodeUUID)).First(&member).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrNotFound
			}
			return err
		}
		if err := tx.Create(&FabricReleasedAddress{NetworkID: networkID, Address: member.Address, Fingerprint: v2.WireGuardFingerprint(member.PublicKey)}).Error; err != nil {
			return err
		}
		if err := tx.Where("network_id = ? AND (src_node_uuid = ? OR dst_node_uuid = ?)", networkID, member.NodeUUID, member.NodeUUID).Delete(&FabricACLRule{}).Error; err != nil {
			return err
		}
		res := tx.Where("network_id = ? AND node_uuid = ?", networkID, strings.TrimSpace(nodeUUID)).Delete(&FabricAllocation{})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return ErrNotFound
		}
		if actor != "" {
			if err := tx.Create(&models.OperationAudit{Actor: actor, Action: "network.member.remove", ClientUUID: member.NodeUUID, Outcome: "ok", Reason: "desired_member_removed_reapply_required", Time: time.Now().UTC()}).Error; err != nil {
				return err
			}
		}
		return tx.Model(&FabricNetwork{}).Where("id = ?", networkID).Updates(map[string]any{"revision": gorm.Expr("revision + 1"), "updated_at": time.Now().UTC()}).Error
	})
}

func (s *Store) RecordNodePublicKey(networkID uint, nodeUUID, publicKey string) error {
	if err := ValidateWireGuardPublicKey(publicKey); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.db.Transaction(func(tx *gorm.DB) error {
		now := time.Now().UTC()
		res := tx.Model(&FabricAllocation{}).
			Where("network_id = ? AND node_uuid = ?", networkID, strings.TrimSpace(nodeUUID)).
			Updates(map[string]any{"public_key": strings.TrimSpace(publicKey), "updated_at": now})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return ErrNotFound
		}
		return tx.Model(&FabricNetwork{}).
			Where("id = ?", networkID).
			Updates(map[string]any{"revision": gorm.Expr("revision + 1"), "updated_at": now}).Error
	})
}

// ConfigureMember updates a member's star-topology role ("hub"/"spoke"),
// optional public endpoint ("host:port"), and WireGuard listen port. Promoting
// a node to "hub" demotes any prior hub in the same network atomically.
func (s *Store) ConfigureMember(networkID uint, nodeUUID, role, endpoint string, listenPort int) (*FabricAllocation, error) {
	nodeUUID = strings.TrimSpace(nodeUUID)
	role = strings.TrimSpace(role)
	endpoint = strings.TrimSpace(endpoint)
	if role == "" {
		role = RoleSpoke
	}
	if role != RoleHub && role != RoleSpoke {
		return nil, fmt.Errorf("%w: role must be hub or spoke", ErrInvalidNetwork)
	}
	if listenPort == 0 {
		listenPort = DefaultListenPort
	}
	if listenPort < 1024 || listenPort > 65535 {
		return nil, fmt.Errorf("%w: listen_port must be within 1024..65535", ErrInvalidNetwork)
	}
	if endpoint != "" {
		host, portStr, err := net.SplitHostPort(endpoint)
		if err != nil || strings.TrimSpace(host) == "" {
			return nil, fmt.Errorf("%w: endpoint must be host:port", ErrInvalidNetwork)
		}
		portNum, convErr := strconv.Atoi(portStr)
		if convErr != nil || portNum < 1 || portNum > 65535 {
			return nil, fmt.Errorf("%w: endpoint port out of range", ErrInvalidNetwork)
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	var updated FabricAllocation
	err := s.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("network_id = ? AND node_uuid = ?", networkID, nodeUUID).First(&updated).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrNotFound
			}
			return err
		}
		now := time.Now().UTC()
		if role == RoleHub {
			if err := tx.Model(&FabricAllocation{}).
				Where("network_id = ? AND role = ? AND node_uuid <> ?", networkID, RoleHub, nodeUUID).
				Updates(map[string]any{"role": RoleSpoke, "updated_at": now}).Error; err != nil {
				return err
			}
		}
		updated.Role = role
		updated.Endpoint = endpoint
		updated.ListenPort = listenPort
		updated.UpdatedAt = now
		if err := tx.Save(&updated).Error; err != nil {
			return err
		}
		return tx.Model(&FabricNetwork{}).
			Where("id = ?", networkID).
			Updates(map[string]any{"revision": gorm.Expr("revision + 1"), "updated_at": now}).Error
	})
	if err != nil {
		return nil, err
	}
	return &updated, nil
}

// BumpRevision performs an optimistic compare-and-swap on the network revision
// to reject concurrent stale plans.
func (s *Store) BumpRevision(networkID uint, expectedRevision int64) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := expectedRevision + 1
	res := s.db.Model(&FabricNetwork{}).
		Where("id = ? AND revision = ?", networkID, expectedRevision).
		Updates(map[string]any{"revision": next, "updated_at": time.Now().UTC()})
	if res.Error != nil {
		return 0, res.Error
	}
	if res.RowsAffected == 0 {
		return 0, ErrRevisionConflict
	}
	return next, nil
}

func usableHostRange(prefix netip.Prefix) (uint32, uint32) {
	masked := prefix.Masked()
	base := addrToUint32(masked.Addr())
	hostBits := 32 - masked.Bits()
	broadcast := base | ((uint32(1) << hostBits) - 1)
	return base + 1, broadcast - 1
}

func addrToUint32(addr netip.Addr) uint32 {
	b := addr.As4()
	return binary.BigEndian.Uint32(b[:])
}

func uint32ToAddr(v uint32) netip.Addr {
	var b [4]byte
	binary.BigEndian.PutUint32(b[:], v)
	return netip.AddrFrom4(b)
}
