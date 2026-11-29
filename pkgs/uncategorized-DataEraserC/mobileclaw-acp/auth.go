package main

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image/png"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/skip2/go-qrcode"
)

// The vendor login lives on the manager API. The QR flow mirrors the desktop
// renderer: create a QR session bound to a locally generated device ID, poll
// its state until the phone confirms it, then exchange it for tokens.
var managerBase = func() string {
	if v := os.Getenv("MOBILECLAW_ACP_MANAGER_URL"); v != "" {
		return strings.TrimSuffix(v, "/")
	}
	return "https://zhenze-huhehaote.cmecloud.cn/desktop/manager"
}()

const desktopTokenSalt = "cmclaw-desktop-token-encryption-salt-v1"

var desktopConfigPath = func() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".config", "com.cmss.mobileclaw-desktop", "config.json")
}()

// storedToken is the bridge's own credential file (0600, temp+rename). It is
// the only place the bridge's login state lives; the desktop client's
// config.json is only ever read, never written.
type storedToken struct {
	AccessToken  string `json:"accessToken"`
	RefreshToken string `json:"refreshToken,omitempty"`
	ExpiresAt    int64  `json:"expiresAt,omitempty"` // epoch milliseconds
	DeviceID     string `json:"deviceId"`
	UpdatedAt    int64  `json:"updatedAt"`
}

func tokenSource(state localState) (string, string) {
	if v := os.Getenv("MOBILECLAW_ACP_TOKEN"); v != "" {
		return v, "MOBILECLAW_ACP_TOKEN"
	}
	if st, err := readTokenStore(state); err == nil && st.AccessToken != "" {
		if st.ExpiresAt == 0 || st.ExpiresAt > time.Now().UnixMilli() {
			return st.AccessToken, "bridge login (mobileclaw-acp --login)"
		}
		return "expired:" + st.AccessToken, "bridge login (expired, run mobileclaw-acp --login)"
	}
	if desktopConfigPath != "" {
		if token, err := desktopConfigToken(); err == nil && token != "" {
			return token, "desktop login (~/.config/com.cmss.mobileclaw-desktop)"
		}
	}
	return "", "not logged in (run mobileclaw-acp --login)"
}

func printLoginStatus(state localState) error {
	_, source := tokenSource(state)
	fmt.Println(source)
	return nil
}

func logout(state localState) error {
	if err := os.Remove(state.tokenPath); err != nil && !os.IsNotExist(err) {
		return err
	}
	fmt.Println("bridge login removed")
	return nil
}

func readTokenStore(state localState) (storedToken, error) {
	var st storedToken
	raw, err := readFileLimited(state.tokenPath, 1<<20)
	if err != nil {
		return st, err
	}
	if err := json.Unmarshal(raw, &st); err != nil {
		return st, err
	}
	return st, nil
}

func writeTokenStore(state localState, st storedToken) error {
	st.UpdatedAt = time.Now().UnixMilli()
	encoded, err := json.Marshal(st)
	if err != nil {
		return err
	}
	return writeFileSync0600(state.tokenPath, encoded)
}

// desktopConfigToken reads (and decrypts) the desktop client's saved token.
// Same file, same layout the engine reads through DesktopConfig; the bridge
// never writes it.
func desktopConfigToken() (string, error) {
	if desktopConfigPath == "" {
		return "", errors.New("no home directory")
	}
	raw, err := readFileLimited(desktopConfigPath, 1<<20)
	if err != nil {
		return "", err
	}
	var cfg struct {
		Token             string `json:"token"`
		RefreshToken      string `json:"refreshToken"`
		SystemFingerprint string `json:"systemFingerprint"`
	}
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return "", err
	}
	if cfg.Token == "" {
		return "", errors.New("desktop config has no token")
	}
	if strings.HasPrefix(cfg.Token, "eyJ") {
		return cfg.Token, nil
	}
	if cfg.SystemFingerprint == "" {
		return "", errors.New("encrypted desktop token without fingerprint")
	}
	return decryptDesktopToken(cfg.Token, cfg.SystemFingerprint)
}

// decryptDesktopToken mirrors the desktop's encryptToken: AES-256-GCM over
// sha256(systemFingerprint + salt), wire format base64(iv || ciphertext || tag).
func decryptDesktopToken(encoded, fingerprint string) (string, error) {
	data, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return "", err
	}
	const ivLen, tagLen = 12, 16
	if len(data) < ivLen+tagLen+1 {
		return "", errors.New("ciphertext too short")
	}
	key := sha256.Sum256(append([]byte(fingerprint), desktopTokenSalt...))
	block, err := aes.NewCipher(key[:])
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	iv, body := data[:ivLen], data[ivLen:len(data)-tagLen]
	plain, err := gcm.Open(nil, iv, append(bytes.Clone(body), data[len(data)-tagLen:]...), nil)
	if err != nil {
		return "", err
	}
	return string(plain), nil
}

// --- QR login -----------------------------------------------------------------

type deviceInfo struct {
	DeviceID      string `json:"deviceId"`
	Hostname      string `json:"hostname"`
	Mac           string `json:"mac"`
	ClientVersion string `json:"clientVersion"`
	Os            string `json:"os"`
}

func loginQR(state localState) error {
	device, err := resolveDevice(state)
	if err != nil {
		return err
	}
	existing, err := readTokenStore(state)
	if err == nil && existing.AccessToken != "" && (existing.ExpiresAt == 0 || existing.ExpiresAt > time.Now().UnixMilli()) {
		fmt.Println("already logged in (bridge). Run `mobileclaw-acp --logout` first to re-login.")
		return nil
	}

	fmt.Fprintln(os.Stderr, "Requesting login QR code ...")
	var qr struct {
		QrID         string `json:"qrId"`
		QrCodeBase64 string `json:"qrCodeBase64"`
		QrCodeURL    string `json:"qrCodeUrl"`
	}
	if err := managerPost("/auth/qrcode", device, &qr); err != nil {
		return fmt.Errorf("create QR code: %w", err)
	}
	if qr.QrID == "" || (qr.QrCodeURL == "" && qr.QrCodeBase64 == "") {
		return errors.New("manager returned an empty QR code")
	}
	// The vendor PNG is 488x488 — one terminal cell per pixel overflows any
	// terminal. The QR content is exactly qrCodeUrl (verified against the
	// live API), so render a compact QR from it and print the link as a
	// login fallback; the vendor image stays as the last resort.
	switch {
	case qr.QrCodeURL != "":
		if err := renderCompactQR(qr.QrCodeURL); err != nil {
			fmt.Fprintln(os.Stderr, "(could not render the QR code:", err, ")")
		}
		fmt.Println("QR link (open on the phone to confirm instead of scanning):", qr.QrCodeURL)
	default:
		if err := renderTerminalQR(qr.QrCodeBase64); err != nil {
			fmt.Fprintln(os.Stderr, "(could not render the QR image in the terminal:", err, ")")
		}
	}

	fmt.Println("Scan the QR code with the MobileClaw phone app to confirm ...")
	pollDeadline := time.Now().Add(3 * time.Minute)
	for {
		if time.Now().After(pollDeadline) {
			return errors.New("QR code confirmation timed out")
		}
		time.Sleep(2 * time.Second)
		var stateResp struct {
			Result string `json:"result"`
		}
		if err := managerPost("/auth/qrstate", map[string]any{
			"deviceId": device.DeviceID, "hostname": device.Hostname, "mac": device.Mac,
			"clientVersion": device.ClientVersion, "os": device.Os, "qrId": qr.QrID,
		}, &stateResp); err != nil {
			continue
		}
		switch stateResp.Result {
		case "1":
			fmt.Fprintln(os.Stderr, "QR code scanned; confirm on the phone ...")
		case "2":
			fmt.Fprintln(os.Stderr, "Confirmed on the phone; exchanging for a token ...")
			var loginResp map[string]any
			if err := managerPost("/auth/qrlogin", map[string]any{
				"deviceId": device.DeviceID, "hostname": device.Hostname, "mac": device.Mac,
				"clientVersion": device.ClientVersion, "os": device.Os, "qrId": qr.QrID,
			}, &loginResp); err != nil {
				return fmt.Errorf("token exchange failed: %w", err)
			}
			access, refresh, expires := unwrapLogin(loginResp)
			if access == "" {
				return fmt.Errorf("login response has no accessToken: %.200s", mustJSON(loginResp))
			}
			if err := writeTokenStore(state, storedToken{
				AccessToken:  access,
				RefreshToken: refresh,
				ExpiresAt:    expires,
				DeviceID:     device.DeviceID,
			}); err != nil {
				return err
			}
			fmt.Println("Logged in. Token stored in", state.tokenPath)
			return nil
		case "-1":
			return errors.New("QR code expired; rerun mobileclaw-acp --login")
		}
	}
}

// managerPost posts JSON to the manager API and unwraps either the raw body
// or a {result: {...}} envelope (the renderer sees both shapes).
func managerPost(path string, body any, out any) error {
	req, err := http.NewRequest(http.MethodPost, managerBase+path, strings.NewReader(string(mustJSON(body))))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := (&http.Client{Timeout: 30 * time.Second}).Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	if resp.StatusCode >= 300 {
		return fmt.Errorf("%s: %d %s", path, resp.StatusCode, strings.TrimSpace(string(data)))
	}
	var envelope struct {
		Result json.RawMessage `json:"result"`
	}
	if json.Unmarshal(data, &envelope) == nil && len(envelope.Result) > 0 && string(envelope.Result) != "null" {
		data = envelope.Result
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(data, out)
}

// unwrapLogin pulls accessToken/refreshToken/expiresAt out of a login or
// refresh response, accepting both epoch-seconds and epoch-millis expiry.
func unwrapLogin(body map[string]any) (string, string, int64) {
	access, _ := body["accessToken"].(string)
	refresh, _ := body["refreshToken"].(string)
	expires := int64(0)
	switch v := body["expiresAt"].(type) {
	case float64:
		expires = int64(v)
		if expires > 0 && expires < 1e10 {
			expires *= 1000
		}
	case string:
		var parsed int64
		if _, err := fmt.Sscanf(v, "%d", &parsed); err == nil {
			expires = parsed
			if expires > 0 && expires < 1e10 {
				expires *= 1000
			}
		}
	}
	return access, refresh, expires
}

func resolveDevice(state localState) (deviceInfo, error) {
	info := deviceInfo{ClientVersion: clientVersion}
	if host, err := os.Hostname(); err == nil {
		info.Hostname = host
	} else {
		info.Hostname = "unknown"
	}
	info.Mac = firstMac()
	if release, err := os.ReadFile("/proc/sys/kernel/osrelease"); err == nil {
		info.Os = strings.TrimSpace(string(release))
	} else {
		info.Os = "linux"
	}

	if st, err := readTokenStore(state); err == nil && st.DeviceID != "" {
		info.DeviceID = st.DeviceID
		return info, nil
	}
	id, err := uuid4()
	if err != nil {
		return info, err
	}
	info.DeviceID = id
	return info, nil
}

func firstMac() string {
	interfaces, err := net.Interfaces()
	if err != nil {
		return ""
	}
	for _, iface := range interfaces {
		if iface.Flags&net.FlagLoopback != 0 || iface.Flags&net.FlagUp == 0 {
			continue
		}
		if mac := iface.HardwareAddr.String(); mac != "" {
			return mac
		}
	}
	return ""
}

func uuid4() (string, error) {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	buf[6] = buf[6]&0x0f | 0x40
	buf[8] = buf[8]&0x3f | 0x80
	h := hex.EncodeToString(buf)
	return h[0:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:], nil
}

// renderCompactQR renders the QR content itself at module granularity (one
// terminal cell per module, half-block rows), sized to fit a normal terminal —
// unlike the vendor's 488px PNG rendered one cell per pixel.
func renderCompactQR(content string) error {
	qr, err := qrcode.New(content, qrcode.Medium)
	if err != nil {
		return err
	}
	grid := qr.Bitmap() // includes the quiet zone
	var out bytes.Buffer
	for y := 0; y < len(grid); y += 2 {
		for x := range grid[y] {
			top, bottom := grid[y][x], false
			if y+1 < len(grid) {
				bottom = grid[y+1][x]
			}
			switch {
			case top && bottom:
				out.WriteString("█")
			case top:
				out.WriteString("▀")
			case bottom:
				out.WriteString("▄")
			default:
				out.WriteString(" ")
			}
		}
		out.WriteString("\n")
	}
	fmt.Print(out.String())
	return nil
}

// renderTerminalQR decodes the vendor's QR PNG and prints it as half-block
// characters; the QR is black-on-white so the mapping is direct. The vendor
// wraps the base64 payload at 60 columns with spaces — the desktop renderer's
// atob strips all whitespace, Go's StdEncoding only skips \r\n — so drop ASCII
// whitespace before decoding.
func renderTerminalQR(pngBase64 string) error {
	clean := strings.Map(func(r rune) rune {
		switch r {
		case ' ', '\t', '\n', '\v', '\f', '\r':
			return -1
		}
		return r
	}, pngBase64)
	raw, err := base64.StdEncoding.DecodeString(clean)
	if err != nil {
		return err
	}
	img, err := png.Decode(bytes.NewReader(raw))
	if err != nil {
		return err
	}
	bounds := img.Bounds()
	width, height := bounds.Dx(), bounds.Dy()
	if width == 0 || height == 0 || width > 4096 || height > 4096 {
		return errors.New("unusable QR image size")
	}
	dark := func(x, y int) bool {
		r, g, b, _ := img.At(bounds.Min.X+x, bounds.Min.Y+y).RGBA()
		return 0.299*float64(r)+0.587*float64(g)+0.114*float64(b) < 32768
	}
	var out bytes.Buffer
	for y := 0; y < height; y += 2 {
		for x := 0; x < width; x++ {
			top, bottom := dark(x, y), false
			if y+1 < height {
				bottom = dark(x, y+1)
			}
			switch {
			case top && bottom:
				out.WriteString("█")
			case top:
				out.WriteString("▀")
			case bottom:
				out.WriteString("▄")
			default:
				out.WriteString(" ")
			}
		}
		out.WriteString("\n")
	}
	fmt.Print(out.String())
	return nil
}

// --- token refresh --------------------------------------------------------------

// refreshIfNeeded swaps a near-expiry bridge token for a fresh one. Desktop
// tokens are left alone: the desktop client refreshes its own file and the
// engine re-reads it per request.
func refreshIfNeeded(state localState) {
	st, err := readTokenStore(state)
	if err != nil || st.RefreshToken == "" || st.AccessToken == "" {
		return
	}
	if st.ExpiresAt == 0 || st.ExpiresAt > time.Now().Add(10*time.Minute).UnixMilli() {
		return
	}
	device, err := resolveDevice(state)
	if err != nil {
		return
	}
	var loginResp map[string]any
	if err := managerPostWithBearer("/auth/refresh", st.RefreshToken, map[string]any{
		"deviceId": device.DeviceID, "hostname": device.Hostname, "mac": device.Mac,
		"clientVersion": device.ClientVersion, "os": device.Os,
	}, &loginResp); err != nil {
		fmt.Fprintln(os.Stderr, "token refresh failed:", err)
		return
	}
	access, refresh, expires := unwrapLogin(loginResp)
	if access == "" {
		fmt.Fprintln(os.Stderr, "token refresh response has no accessToken")
		return
	}
	if refresh != "" {
		st.RefreshToken = refresh
	}
	st.AccessToken = access
	st.ExpiresAt = expires
	if err := writeTokenStore(state, st); err != nil {
		fmt.Fprintln(os.Stderr, "token store update failed:", err)
	}
}

func managerPostWithBearer(path, token string, body any, out any) error {
	req, err := http.NewRequest(http.MethodPost, managerBase+path, strings.NewReader(string(mustJSON(body))))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := (&http.Client{Timeout: 30 * time.Second}).Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	if resp.StatusCode >= 300 {
		return fmt.Errorf("%s: %d %s", path, resp.StatusCode, strings.TrimSpace(string(data)))
	}
	var envelope struct {
		Result json.RawMessage `json:"result"`
	}
	if json.Unmarshal(data, &envelope) == nil && len(envelope.Result) > 0 && string(envelope.Result) != "null" {
		data = envelope.Result
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(data, out)
}

// --- small file helpers ----------------------------------------------------------

func readFileLimited(path string, limit int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, limit))
}

func writeFileSync0600(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp := filepath.Join(dir, fmt.Sprintf(".%s.tmp-%d", filepath.Base(path), os.Getpid()))
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}
