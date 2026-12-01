package main

import (
	"bufio"
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"image/png"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unsafe"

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
	// UserID is the bound account identity. Every /auth/refresh must carry
	// it: the vendor drops the binding on a userId-less refresh and the
	// token stops answering chat/completions (2026-11-30).
	UserID    string `json:"userId,omitempty"`
	UpdatedAt int64  `json:"updatedAt"`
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

// encryptDesktopToken is the inverse of decryptDesktopToken: the engine's
// DesktopConfig only reads token from the desktop config file, so the bridge
// writes its own (valid) token into a private config copy with the same
// fingerprint-derived key.
func encryptDesktopToken(token, fingerprint string) (string, error) {
	key := sha256.Sum256(append([]byte(fingerprint), desktopTokenSalt...))
	block, err := aes.NewCipher(key[:])
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	iv := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, iv); err != nil {
		return "", err
	}
	sealed := gcm.Seal(nil, iv, []byte(token), nil)
	return base64.StdEncoding.EncodeToString(append(iv, sealed...)), nil
}

// desktopAIProvider returns the provider the paired desktop is subscribed to;
// refresh bodies need it to bind the token to CIDC-RP-48 benefits.
func desktopAIProvider() string {
	if desktopConfigPath == "" {
		return "CIDC-RP-48"
	}
	raw, err := readFileLimited(desktopConfigPath, 1<<20)
	if err != nil {
		return "CIDC-RP-48"
	}
	var cfg struct {
		AIProvider string `json:"aiProvider"`
	}
	if json.Unmarshal(raw, &cfg) != nil || cfg.AIProvider == "" {
		return "CIDC-RP-48"
	}
	return cfg.AIProvider
}

// --- QR login -----------------------------------------------------------------

type deviceInfo struct {
	DeviceID      string `json:"deviceId"`
	Hostname      string `json:"hostname"`
	Mac           string `json:"mac"`
	ClientVersion string `json:"clientVersion"`
	Os            string `json:"os"`
}

// ensureLoggedOut refuses a second login while the bridge store already holds
// a usable token, so --login* never silently replaces a working credential.
func ensureLoggedOut(state localState) error {
	existing, err := readTokenStore(state)
	if err == nil && existing.AccessToken != "" && (existing.ExpiresAt == 0 || existing.ExpiresAt > time.Now().UnixMilli()) {
		return errors.New("already logged in (bridge). Run `mobileclaw-acp --logout` first to re-login")
	}
	return nil
}

// deviceBody is the identity payload the manager expects on every auth call:
// the device fields plus per-call extras.
func deviceBody(device deviceInfo, extra map[string]any) map[string]any {
	body := map[string]any{
		"deviceId":      device.DeviceID,
		"hostname":      device.Hostname,
		"mac":           device.Mac,
		"clientVersion": device.ClientVersion,
		"os":            device.Os,
	}
	for key, value := range extra {
		body[key] = value
	}
	return body
}

// storeLogin exchanges a login/refresh payload for the bridge token store and
// runs the desktop's post-login identity binding: a bare login token answers
// /user-subjects but every /desktop/v1/chat/completions call fails with 500
// until the token was refreshed once with userId (renderer Je() flow, reversed
// 2026-11-30 — the vendor reports the unbound token as a plain server error,
// not 401).
func storeLogin(state localState, device deviceInfo, loginResp map[string]any) error {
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
	if err := postLoginBind(state, device); err != nil {
		return fmt.Errorf("login stored in %s, but identity binding failed — chat/completions "+
			"will fail until bound; run `mobileclaw-acp --logout` then `--login` to retry: %w",
			state.tokenPath, err)
	}
	fmt.Println("Logged in. Token stored in", state.tokenPath)
	return nil
}

func loginQR(state localState) error {
	device, err := resolveDevice(state)
	if err != nil {
		return err
	}
	if err := ensureLoggedOut(state); err != nil {
		fmt.Println(err)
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
			// Silent polling hid the vendor's {"result":"0"} shape from the
			// renderer: keep the failure visible, the login must not sit mute.
			fmt.Fprintln(os.Stderr, "qrstate poll failed:", err)
			continue
		}
		switch stateResp.Result {
		case "1":
			fmt.Fprintln(os.Stderr, "QR code scanned; confirm on the phone ...")
		case "2":
			fmt.Fprintln(os.Stderr, "Confirmed on the phone; exchanging for a token ...")
			var loginResp map[string]any
			if err := managerPost("/auth/qrlogin", deviceBody(device, map[string]any{"qrId": qr.QrID}), &loginResp); err != nil {
				return fmt.Errorf("token exchange failed: %w", err)
			}
			return storeLogin(state, device, loginResp)
		case "-1":
			return errors.New("QR code expired; rerun mobileclaw-acp --login")
		}
	}
}

// --- phone and password login ----------------------------------------------------
//
// The desktop renderer offers two non-QR flows, both keyed to the same device
// fields the QR flow uses (reversed from the renderer bundle, 2026-11-29):
//   - SMS code: POST /auth/captcha {device, phoneEnc} sends the code, then
//     POST /auth/login {device, captcha=<code>, phoneEnc} returns the token.
//   - Password: POST /auth/password/login {device, phoneEnc, passwordEnc}.
// phoneEnc/passwordEnc are RSAES-PKCS1-V1_5 over the embedded public key,
// base64. SIM one-tap login (/auth/sim/login) needs carrier SIM provisioning
// and is not reachable from a desktop CLI.

// managerRSAPublicKeyPEM is embedded in the desktop renderer and used for
// phoneEnc/passwordEnc. The label says PKCS#1 but the DER is SubjectPublicKeyInfo;
// parse both shapes.
const managerRSAPublicKeyPEM = `-----BEGIN RSA PUBLIC KEY-----
MIIBIjANBgkqhkiG9w0BAQEFAAOCAQ8AMIIBCgKCAQEAuq7b8g1uhnRitWzqgx4P
suXsDpJqg17imlz7vToQIAziX9IcclWE0sGXiQzsCTKHr4zFASc6GIQsJgjph9n7
jBzChmBul2+KhIbXzxzOC/ohUZWXq7k1OC+Kj3jD8V6LXwi3WE0+lU5q8AJ3FDGX
X4L7ibvohuic/FfeDBgJ6BaGCr7AnzxCj7BjU/5di1ThhSZoxVR0C16Yerk5bwo5
odmHKiu5jgjaT67oJTjLFnb7MXiMKB+8lNT016bcmOcE7BGCxcUSQANcJUPftVdu
cdlk5qN4D0Z1rcxb+s69O+wcprFkl0iAtE+vv8sFX/B0iIzpB9Mak+kC+sbjuYuX
AwIDAQAB
-----END RSA PUBLIC KEY-----`

// managerEncrypt mirrors the renderer's ii.encrypt: RSA PKCS1 v1.5, base64.
func managerEncrypt(plain string) (string, error) {
	block, _ := pem.Decode([]byte(managerRSAPublicKeyPEM))
	if block == nil {
		return "", errors.New("embedded RSA public key is not valid PEM")
	}
	var pub *rsa.PublicKey
	if key, err := x509.ParsePKIXPublicKey(block.Bytes); err == nil {
		rsaKey, ok := key.(*rsa.PublicKey)
		if !ok {
			return "", errors.New("embedded login key is not RSA")
		}
		pub = rsaKey
	} else if key, err := x509.ParsePKCS1PublicKey(block.Bytes); err == nil {
		pub = key
	} else {
		return "", errors.New("embedded RSA public key does not parse")
	}
	ciphertext, err := rsa.EncryptPKCS1v15(rand.Reader, pub, []byte(plain))
	if err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(ciphertext), nil
}

func validPhone(phone string) bool {
	match, _ := regexp.MatchString(`^1[3-9]\d{9}$`, phone)
	return match
}

func loginPhone(state localState, phone string) error {
	if !validPhone(phone) {
		return fmt.Errorf("%q is not a mainland China mobile number", phone)
	}
	device, err := resolveDevice(state)
	if err != nil {
		return err
	}
	if err := ensureLoggedOut(state); err != nil {
		fmt.Println(err)
		return nil
	}
	phoneEnc, err := managerEncrypt(phone)
	if err != nil {
		return err
	}
	fmt.Fprintln(os.Stderr, "Requesting an SMS login code ...")
	if err := managerPost("/auth/captcha", deviceBody(device, map[string]any{"phoneEnc": phoneEnc}), nil); err != nil {
		return fmt.Errorf("send SMS code: %w", err)
	}
	fmt.Fprintln(os.Stderr, "SMS code sent; type it in and press Enter:")
	code, err := bufio.NewReader(os.Stdin).ReadString('\n')
	if err != nil && code == "" {
		return err
	}
	code = strings.TrimSpace(code)
	if code == "" {
		return errors.New("empty SMS code")
	}
	fmt.Fprintln(os.Stderr, "Exchanging the code for a token ...")
	var loginResp map[string]any
	if err := managerPost("/auth/login", deviceBody(device, map[string]any{"phoneEnc": phoneEnc, "captcha": code}), &loginResp); err != nil {
		return fmt.Errorf("SMS code login failed: %w", err)
	}
	return storeLogin(state, device, loginResp)
}

func loginPassword(state localState, phone string) error {
	if !validPhone(phone) {
		return fmt.Errorf("%q is not a mainland China mobile number", phone)
	}
	device, err := resolveDevice(state)
	if err != nil {
		return err
	}
	if err := ensureLoggedOut(state); err != nil {
		fmt.Println(err)
		return nil
	}
	phoneEnc, err := managerEncrypt(phone)
	if err != nil {
		return err
	}
	fmt.Fprintln(os.Stderr, "Enter the account password (input hidden):")
	password, err := readPasswordStdin()
	if err != nil {
		return err
	}
	if password == "" {
		return errors.New("empty password")
	}
	passwordEnc, err := managerEncrypt(password)
	if err != nil {
		return err
	}
	fmt.Fprintln(os.Stderr, "Exchanging the password for a token ...")
	var loginResp map[string]any
	if err := managerPost("/auth/password/login", deviceBody(device, map[string]any{
		"phoneEnc": phoneEnc, "passwordEnc": passwordEnc,
	}), &loginResp); err != nil {
		return fmt.Errorf("password login failed: %w", err)
	}
	return storeLogin(state, device, loginResp)
}

// readPasswordStdin turns off echo on stdin for one line; best effort, falling
// back to visible input when the terminal ioctl is unavailable (pipe, test).
func readPasswordStdin() (string, error) {
	var old syscall.Termios
	if err := ioctlTermios(int(syscall.Stdin), syscall.TCGETS, &old); err == nil {
		noecho := old
		noecho.Lflag &^= syscall.ECHO
		if err := ioctlTermios(int(syscall.Stdin), syscall.TCSETS, &noecho); err == nil {
			defer ioctlTermios(int(syscall.Stdin), syscall.TCSETS, &old)
		}
	}
	line, err := bufio.NewReader(os.Stdin).ReadString('\n')
	if err != nil && line == "" {
		return "", err
	}
	fmt.Fprintln(os.Stderr)
	return strings.TrimRight(line, "\r\n"), nil
}

func ioctlTermios(fd int, req uint, termios *syscall.Termios) error {
	_, _, errno := syscall.Syscall6(syscall.SYS_IOCTL, uintptr(fd), uintptr(req),
		uintptr(unsafe.Pointer(termios)), 0, 0, 0)
	if errno != 0 {
		return errno
	}
	return nil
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
	return parseManagerResponse(data, out)
}

// parseManagerResponse unwraps a {result: {...}} envelope only when the value
// is an object. The manager mixes shapes: /auth/qrcode answers flat, but
// /auth/qrstate answers {"result":"0"} — unwrapping the string left a bare
// JSON string that cannot unmarshal into a struct, which silently killed the
// QR poll loop (regression 2026-11-29: scanned confirmations never landed).
func parseManagerResponse(data []byte, out any) error {
	var envelope struct {
		Result json.RawMessage `json:"result"`
	}
	if json.Unmarshal(data, &envelope) == nil && len(envelope.Result) > 0 &&
		string(envelope.Result) != "null" &&
		strings.HasPrefix(strings.TrimSpace(string(envelope.Result)), "{") {
		data = envelope.Result
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(data, out)
}

// unwrapLogin pulls accessToken/refreshToken/expiresAt out of a login or
// refresh response, accepting every expiry shape the vendor uses.
func unwrapLogin(body map[string]any) (string, string, int64) {
	access, _ := body["accessToken"].(string)
	refresh, _ := body["refreshToken"].(string)
	return access, refresh, expiresAtMillis(body["expiresAt"])
}

// expiresAtMillis normalizes the vendor's expiresAt shapes: epoch numbers in
// seconds or millis (bare or as a string) and date-time strings. A date like
// "2026-12-30 15:04:05" once went through Sscanf, which read the leading
// "2026" as an epoch and multiplied it — every token was born "expired"
// (2026-11-29). Anything that does not parse, or parses before 2020, becomes
// 0: no expiry information beats a nonsense deadline.
func expiresAtMillis(v any) int64 {
	const floor = int64(1577836800000) // 2020-01-01
	normalize := func(ms int64) int64 {
		if ms > 0 && ms < 1e10 {
			ms *= 1000 // seconds
		}
		if ms < floor {
			return 0
		}
		return ms
	}
	switch v := v.(type) {
	case float64:
		return normalize(int64(v))
	case string:
		s := strings.TrimSpace(v)
		if parsed, err := strconv.ParseInt(s, 10, 64); err == nil {
			return normalize(parsed)
		}
		for _, layout := range []string{"2006-01-02 15:04:05", "2006-01-02T15:04:05", time.RFC3339} {
			if ts, err := time.ParseInLocation(layout, s, time.Local); err == nil {
				return normalize(ts.UnixMilli())
			}
		}
	}
	return 0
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
func refreshIfNeeded(state localState, force ...bool) {
	st, err := readTokenStore(state)
	if err != nil || st.RefreshToken == "" || st.AccessToken == "" {
		return
	}
	if len(force) == 0 && (st.ExpiresAt == 0 || st.ExpiresAt > time.Now().Add(10*time.Minute).UnixMilli()) {
		return
	}
	device, err := resolveDevice(state)
	if err != nil {
		return
	}
	// A refresh body without userId drops the identity binding the vendor
	// gave the token (2026-11-30: every chat/completions call 500s on an
	// unbound token, even a model that answered before). Carry the stored
	// account along; when the store predates the field, resolve it first —
	// a dead access token gets renewed once so /user-subjects can answer,
	// and an ambiguous account stays unbound (no guessing).
	if st.UserID == "" {
		st.UserID = lookupSingleUserSubject(st.AccessToken)
		if st.UserID == "" {
			if renewed, err := swapToken(state, st, device, map[string]any{"aiProvider": desktopAIProvider()}); err == nil {
				st = renewed // may already carry userSubject.userId
				if st.UserID == "" {
					st.UserID = lookupSingleUserSubject(st.AccessToken)
				}
			}
		}
	}
	// The desktop binds the refreshed token to its aiProvider in the same
	// request (second refresh of its bootstrap). Without it the token answers
	// ordinary models but CIDC-RP-48 gateways reject it with 401.
	extra := map[string]any{"aiProvider": desktopAIProvider()}
	if st.UserID != "" {
		extra["userId"] = st.UserID
	}
	if _, err := swapToken(state, st, device, extra); err != nil {
		fmt.Fprintln(os.Stderr, "token refresh failed:", err)
	}
}

// swapToken posts /auth/refresh (refresh token as bearer) with the device
// fields plus extra identity fields, persists the rotated pair and returns
// the updated store. This is the one place token rotation happens.
func swapToken(state localState, st storedToken, device deviceInfo, extra map[string]any) (storedToken, error) {
	var loginResp map[string]any
	if err := managerPostWithBearer("/auth/refresh", st.RefreshToken, deviceBody(device, extra), &loginResp); err != nil {
		return st, fmt.Errorf("identity refresh (%s): %w", strings.Join(sortedKeys(extra), ","), err)
	}
	access, refresh, expires := unwrapLogin(loginResp)
	if access == "" {
		return st, errors.New("refresh response has no accessToken")
	}
	if refresh != "" {
		st.RefreshToken = refresh
	}
	st.AccessToken = access
	st.ExpiresAt = expires
	if subject := refreshUserSubject(loginResp); subject != "" {
		st.UserID = subject
	}
	if err := writeTokenStore(state, st); err != nil {
		return st, err
	}
	return st, nil
}

// lookupSingleUserSubject resolves the account behind a token; empty unless
// /user-subjects answers with exactly one subject (multi-account stays
// unresolved instead of guessing).
func lookupSingleUserSubject(token string) string {
	var subjects []managerUserSubject
	if err := managerGetWithBearer("/user-subjects", token, &subjects); err != nil || len(subjects) != 1 {
		return ""
	}
	return subjects[0].UserID
}

// refreshUserSubject pulls the account id out of a refresh response's
// userSubject object, so the store keeps carrying it across rotations.
func refreshUserSubject(loginResp map[string]any) string {
	subject, _ := loginResp["userSubject"].(map[string]any)
	if subject == nil {
		return ""
	}
	id, _ := subject["userId"].(string)
	return id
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
	return parseManagerResponse(data, out)
}

// managerGetWithBearer issues an authorized GET and decodes a flat or
// {"result":[...]} list body. The object-only unwrap in parseManagerResponse
// cannot see a list envelope, so the raw envelope value gets a second try.
func managerGetWithBearer(path, token string, out any) error {
	req, err := http.NewRequest(http.MethodGet, managerBase+path, nil)
	if err != nil {
		return err
	}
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
	if json.Unmarshal(data, out) == nil {
		return nil
	}
	var envelope struct {
		Result json.RawMessage `json:"result"`
	}
	if json.Unmarshal(data, &envelope) == nil && len(envelope.Result) > 0 &&
		string(envelope.Result) != "null" && json.Unmarshal(envelope.Result, out) == nil {
		return nil
	}
	return fmt.Errorf("%s: cannot decode response %.200s", path, strings.TrimSpace(string(data)))
}

// --- post-login identity binding -------------------------------------------------

// The renderer completes every login (Je() flow, index-CiVL1p2h.js, reversed
// 2026-11-30) with two optional binding refreshes against the refresh token:
// one carrying the chosen userId, and — only when /member-subjects is
// non-empty — one carrying the chosen enterprise. Skipping them leaves a bare
// token that passes /user-subjects but 500s on chat/completions. With more
// than one account or enterprise the renderer asks; the bridge refuses to
// guess and reports the choices instead.

type managerUserSubject struct {
	UserID     string `json:"userId"`
	Username   string `json:"username"`
	CustomerID string `json:"customerId"`
}

type managerMemberSubject struct {
	ResID     string `json:"resId"`
	ResName   string `json:"resName"`
	ResUserID string `json:"resUserId"`
	MemID     string `json:"memId"`
	MemName   string `json:"memName"`
	OrgID     string `json:"orgId"`
	OrgName   string `json:"orgName"`
}

// postLoginBind runs the binding refreshes and persists each rotated token
// pair. A personal account stops after the userId round (the renderer goes to
// setWorkspace("personal") on an empty member list).
func postLoginBind(state localState, device deviceInfo) error {
	st, err := readTokenStore(state)
	if err != nil || st.AccessToken == "" || st.RefreshToken == "" {
		return errors.New("stored login has no token pair to bind")
	}

	var subjects []managerUserSubject
	if err := managerGetWithBearer("/user-subjects", st.AccessToken, &subjects); err != nil {
		return fmt.Errorf("list user subjects: %w", err)
	}
	if len(subjects) == 0 {
		return errors.New("no user account answers /user-subjects for this login")
	}
	if len(subjects) > 1 {
		choices := make([]string, 0, len(subjects))
		for _, s := range subjects {
			choices = append(choices, s.Username+" ("+s.UserID+")")
		}
		return fmt.Errorf("%d user accounts after login; cannot choose one: %s",
			len(subjects), strings.Join(choices, ", "))
	}
	userID := subjects[0].UserID
	// Remember the account before the first rotation write so the store
	// carries it even on a personal account (single binding round).
	st.UserID = userID
	st, err = bindIdentity(state, st, device, map[string]any{"userId": userID})
	if err != nil {
		return err
	}

	var members []managerMemberSubject
	if err := managerGetWithBearer("/member-subjects", st.AccessToken, &members); err != nil {
		return fmt.Errorf("list member subjects: %w", err)
	}
	if len(members) == 0 {
		return nil
	}
	if len(members) > 1 {
		choices := make([]string, 0, len(members))
		for _, m := range members {
			choices = append(choices, m.MemName+"/"+m.OrgName+" (memId "+m.MemID+", orgId "+m.OrgID+")")
		}
		return fmt.Errorf("%d enterprises after login; cannot choose one: %s",
			len(members), strings.Join(choices, ", "))
	}
	member := members[0]
	st, err = bindIdentity(state, st, device, map[string]any{
		"userId":    userID,
		"resId":     member.ResID,
		"memId":     member.MemID,
		"resUserId": member.ResUserID,
		"orgId":     member.OrgID,
	})
	if err != nil {
		return err
	}
	return nil
}

// bindIdentity swaps the token pair for one carrying extra identity fields;
// see swapToken, the single rotation implementation.
func bindIdentity(state localState, st storedToken, device deviceInfo, extra map[string]any) (storedToken, error) {
	return swapToken(state, st, device, extra)
}

func sortedKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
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
