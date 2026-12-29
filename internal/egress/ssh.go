package egress

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
)

// Target is one jump-host SSH configuration with decrypted credentials.
type Target struct {
	ID          string
	Host        string
	Port        int
	Username    string
	AuthType    string // "password" or "key"
	Secret      string
	Passphrase  string
	HostKeyPath string // TOFU pinned host key; a change refuses connection
}

// DialSSH connects to the jump host over SSH. Caller closes the returned client.
func DialSSH(item Target) (*ssh.Client, error) {
	if strings.TrimSpace(item.Host) == "" {
		return nil, fmt.Errorf("missing host")
	}
	if strings.TrimSpace(item.Username) == "" {
		item.Username = "root"
	}
	var auth []ssh.AuthMethod
	if strings.EqualFold(item.AuthType, "key") {
		var signer ssh.Signer
		var err error
		pem := []byte(item.Secret)
		if item.Passphrase != "" {
			signer, err = ssh.ParsePrivateKeyWithPassphrase(pem, []byte(item.Passphrase))
		} else {
			signer, err = ssh.ParsePrivateKey(pem)
		}
		if err != nil {
			return nil, fmt.Errorf("read private key: %w", err)
		}
		auth = []ssh.AuthMethod{ssh.PublicKeys(signer)}
	} else {
		auth = []ssh.AuthMethod{ssh.Password(item.Secret)}
	}
	if item.Port <= 0 {
		item.Port = 22
	}
	addr := net.JoinHostPort(strings.TrimSpace(item.Host), strconv.Itoa(item.Port))
	return ssh.Dial("tcp", addr, &ssh.ClientConfig{
		User:            item.Username,
		Auth:            auth,
		HostKeyCallback: hostKeyCallback(item.HostKeyPath),
		Timeout:         12 * time.Second,
	})
}

// CheckHostKey implements Trust-On-First-Use (TOFU) host key pinning.
func CheckHostKey(path string, key ssh.PublicKey) error {
	if path == "" {
		return fmt.Errorf("missing host key path")
	}
	if key == nil {
		return fmt.Errorf("missing host key")
	}
	got := key.Marshal()
	existing, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return err
		}
		return os.WriteFile(path, got, 0o600)
	}
	if err != nil {
		return err
	}
	if !bytes.Equal(bytes.TrimSpace(existing), got) {
		return fmt.Errorf("jump host key changed; refusing to connect")
	}
	return nil
}

func hostKeyCallback(path string) ssh.HostKeyCallback {
	return func(hostname string, _ net.Addr, key ssh.PublicKey) error {
		if err := CheckHostKey(path, key); err != nil {
			return fmt.Errorf("%s: %w", hostname, err)
		}
		return nil
	}
}

// HostKeyFile returns the TOFU pinned host-key file path for a server ID.
func HostKeyFile(dataDir, serverID string) string {
	sum := sha256.Sum256([]byte(serverID))
	return filepath.Join(dataDir, "egress-hostkeys", fmt.Sprintf("%x.pub", sum[:8]))
}

// LoadOrCreateSecretKey returns a persistent 32-byte encryption key stored
// with mode 0600 under dataDir/egress.key.
func LoadOrCreateSecretKey(dataDir string) ([]byte, error) {
	path := filepath.Join(dataDir, "egress.key")
	raw, err := os.ReadFile(path)
	if err == nil && len(raw) >= 32 {
		return raw[:32], nil
	}
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return nil, err
	}
	key := make([]byte, 32)
	if _, err := io.ReadFull(rand.Reader, key); err != nil {
		return nil, err
	}
	if err := os.WriteFile(path, key, 0o600); err != nil {
		return nil, err
	}
	return key, nil
}

const encPrefix = "enc:v1:"

// SealSecret encrypts plaintext with AES-256-GCM. Empty input returns "".
func SealSecret(key []byte, plaintext string) (string, error) {
	if plaintext == "" {
		return "", nil
	}
	sum := sha256.Sum256(key)
	blk, err := aes.NewCipher(sum[:])
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(blk)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", err
	}
	ct := gcm.Seal(nonce, nonce, []byte(plaintext), nil)
	return encPrefix + base64.StdEncoding.EncodeToString(ct), nil
}

// OpenSecret decrypts a value produced by SealSecret. Empty input returns "".
func OpenSecret(key []byte, sealed string) (string, error) {
	if sealed == "" {
		return "", nil
	}
	if !strings.HasPrefix(sealed, encPrefix) {
		return "", fmt.Errorf("secret is not encrypted with expected envelope")
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(sealed, encPrefix))
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(key)
	blk, err := aes.NewCipher(sum[:])
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(blk)
	if err != nil {
		return "", err
	}
	if len(raw) < gcm.NonceSize() {
		return "", fmt.Errorf("ciphertext too short")
	}
	plain, err := gcm.Open(nil, raw[:gcm.NonceSize()], raw[gcm.NonceSize():], nil)
	if err != nil {
		return "", err
	}
	return string(plain), nil
}

// TestTarget verifies SSH login and optionally checks command availability on
// the jump host. Returns round-trip latency and missing command names (if any).
func TestTarget(item Target, probeCommands []string) (latencyMs int64, missing []string, err error) {
	start := time.Now()
	client, err := DialSSH(item)
	if err != nil {
		return time.Since(start).Milliseconds(), nil, err
	}
	defer client.Close()
	if len(probeCommands) > 0 {
		cmds, perr := ParseCommands(probeCommands)
		if perr != nil {
			return time.Since(start).Milliseconds(), nil, perr
		}
		if len(cmds) > 0 {
			miss, merr := missingCommands(client, cmds)
			return time.Since(start).Milliseconds(), miss, merr
		}
	}
	if err := sshRun(client, "echo ok", nil, nil, nil); err != nil {
		return time.Since(start).Milliseconds(), nil, err
	}
	return time.Since(start).Milliseconds(), nil, nil
}
