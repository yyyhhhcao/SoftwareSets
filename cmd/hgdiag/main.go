package main

import (
	"bytes"
	"cmp"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	mrand "math/rand/v2"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"douyin/internal/hg"
	"douyin/internal/hg/hgsign"
	"github.com/beilunyang/openhongguo/adapters/filestore"
	"github.com/beilunyang/openhongguo/sdk"
	"github.com/beilunyang/openhongguo/sdk/model"
	"golang.org/x/net/http/httpproxy"
)

const (
	accountAPIBase           = "https://api5-normal-sinfonlinea.fqnovel.com"
	appAID                   = "8662"
	appName                  = "novelread"
	appPackage               = "com.phoenix.read"
	defaultFallbackEpisodeID = "7690432532176718873"
	maxResponseBytes         = 8 << 20
	maxConfigBytes           = 64 << 10
	defaultVersionCode       = "74332"
	defaultVersionName       = "7.4.3.32"
	altVersionCode           = "74532"
	altVersionName           = "7.4.5.32"
)

type cliOptions struct {
	direct            bool
	proxy             bool
	epID              string
	profilePath       string
	timeout           time.Duration
	ablate            bool
	noAblate          bool
	configURL         string
	pubKey            string
	dumpDefaultConfig bool
	signConfig        string
	keyPath           string
	keySet            bool
	outPath           string
	verifyR2          bool
}

func main() {
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}

func run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	var opts cliOptions
	fs := flag.NewFlagSet("hgdiag", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.BoolVar(&opts.direct, "direct", true, "connect directly to Hongguo API/CDN (bypass proxy env)")
	fs.BoolVar(&opts.proxy, "proxy", false, "use system proxy env (equivalent to -direct=false)")
	fs.StringVar(&opts.epID, "ep", "", "episode ID to probe (default: first discovered episode, fallback "+defaultFallbackEpisodeID+")")
	fs.StringVar(&opts.profilePath, "profile", "", "optional hongguo-device.json path (copied read-only into temp dir)")
	fs.DurationVar(&opts.timeout, "timeout", 30*time.Second, "timeout per diagnostic phase")
	fs.BoolVar(&opts.ablate, "ablate", false, "run v5_player signing/header ablation matrix")
	fs.BoolVar(&opts.noAblate, "no-ablate", false, "disable automatic ablation when v5_player returns empty HTTP 200")
	fs.StringVar(&opts.configURL, "config-url", hg.DefaultPlaybackConfigURL, "remote signed PlaybackConfig URL")
	fs.StringVar(&opts.pubKey, "pub-key", hg.DefaultPlaybackConfigPublicKey, "base64 Ed25519 public key for PlaybackConfig verification")
	fs.BoolVar(&opts.dumpDefaultConfig, "dump-default-config", false, "print indented JSON of hg.DefaultPlaybackConfig() to stdout")
	fs.StringVar(&opts.signConfig, "sign-config", "", "sign PlaybackConfig JSON file (or '-' for stdin)")
	fs.StringVar(&opts.keyPath, "key", "", "Ed25519 private key file for -sign-config")
	fs.StringVar(&opts.outPath, "out", "", "output file for -sign-config (default: stdout)")
	fs.BoolVar(&opts.verifyR2, "verify-r2", false, "fetch and verify live R2 signed PlaybackConfig")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "hgdiag: unexpected positional arguments: %s\n", strings.Join(fs.Args(), " "))
		return 2
	}
	if opts.proxy {
		opts.direct = false
	}
	if opts.timeout <= 0 {
		fmt.Fprintln(stderr, "hgdiag: -timeout must be positive")
		return 2
	}
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "key" {
			opts.keySet = true
		}
	})

	subModes := 0
	if opts.dumpDefaultConfig {
		subModes++
	}
	if opts.signConfig != "" {
		subModes++
	}
	if opts.verifyR2 {
		subModes++
	}
	if subModes > 1 {
		fmt.Fprintln(stderr, "hgdiag: -dump-default-config, -sign-config, and -verify-r2 are mutually exclusive")
		return 2
	}

	switch {
	case opts.dumpDefaultConfig:
		if err := runDumpDefaultConfig(stdout); err != nil {
			fmt.Fprintf(stderr, "hgdiag: %v\n", err)
			return 1
		}
		return 0
	case opts.signConfig != "":
		if err := runSignConfig(opts, stdin, stdout, stderr); err != nil {
			fmt.Fprintf(stderr, "hgdiag: %v\n", err)
			return 1
		}
		return 0
	case opts.verifyR2:
		if err := runVerifyR2(opts, stdout); err != nil {
			fmt.Fprintf(stderr, "hgdiag: %v\n", err)
			return 1
		}
		return 0
	case opts.ablate:
		if err := runAblateMode(opts, stdout, stderr); err != nil {
			fmt.Fprintf(stderr, "hgdiag: %v\n", err)
			return 1
		}
		return 0
	default:
		if !runHealthCheck(opts, stdout, stderr) {
			return 1
		}
		return 0
	}
}

func runDumpDefaultConfig(stdout io.Writer) error {
	out, err := json.MarshalIndent(hg.DefaultPlaybackConfig(), "", "  ")
	if err != nil {
		return err
	}
	_, err = stdout.Write(append(out, '\n'))
	return err
}

func runSignConfig(opts cliOptions, stdin io.Reader, stdout, stderr io.Writer) error {
	expectedPub, err := hg.ParseEd25519PublicKey(opts.pubKey)
	if err != nil {
		return err
	}

	var raw []byte
	if opts.signConfig == "-" {
		raw, err = io.ReadAll(io.LimitReader(stdin, maxConfigBytes+1))
	} else {
		raw, err = readBoundedFile(opts.signConfig, maxConfigBytes+1)
	}
	if err != nil {
		return fmt.Errorf("read config input: %w", err)
	}
	if len(raw) > maxConfigBytes {
		return fmt.Errorf("config input exceeds %d bytes", maxConfigBytes)
	}

	var cfg hg.PlaybackConfig
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&cfg); err != nil {
		return fmt.Errorf("parse PlaybackConfig JSON: %w", err)
	}
	if err := ensureEOF(dec); err != nil {
		return fmt.Errorf("parse PlaybackConfig JSON: %w", err)
	}

	priv, err := loadPrivateKey(opts.keyPath, opts.keySet)
	if err != nil {
		return err
	}
	derivedPub, ok := priv.Public().(ed25519.PublicKey)
	if !ok || !bytes.Equal(derivedPub, expectedPub) {
		return errors.New("private key does not match expected public key")
	}

	signedBytes, err := hg.SignPlaybackConfig(cfg, priv)
	if err != nil {
		return err
	}
	verified, err := hg.VerifyPlaybackConfig(signedBytes, expectedPub)
	if err != nil {
		return fmt.Errorf("post-sign self-verification failed: %w", err)
	}

	if opts.outPath == "" || opts.outPath == "-" {
		_, err = stdout.Write(signedBytes)
		return err
	}
	if err := writeFileAtomic(opts.outPath, signedBytes, 0o644); err != nil {
		return err
	}
	fmt.Fprintf(stderr, "hgdiag: signed and verified rev=%d routes=%s flags=%s -> %s\n",
		verified.Revision, formatRoutes(verified.Routes), verified.FlagsHex, opts.outPath)
	return nil
}

func ensureEOF(dec *json.Decoder) error {
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		if err == nil {
			return errors.New("unexpected trailing JSON token")
		}
		return err
	}
	return nil
}

func defaultUpdaterKeyPath() (string, error) {
	if p := strings.TrimSpace(os.Getenv("MYGO_UPDATER_KEY_FILE")); p != "" {
		return p, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve home directory for default key path: %w", err)
	}
	return filepath.Join(home, "Library", "Application Support", "mygo", "update-keys", "MyDouyin", "mygo-update.key"), nil
}

func loadPrivateKey(flagPath string, flagSet bool) (ed25519.PrivateKey, error) {
	if flagSet {
		raw, err := readBoundedFile(flagPath, 4096)
		if err != nil {
			return nil, fmt.Errorf("read private key file %q: %w", flagPath, err)
		}
		priv, err := hg.ParseEd25519PrivateKey(string(raw))
		if err != nil {
			return nil, fmt.Errorf("invalid private key in %q: %w", flagPath, err)
		}
		return priv, nil
	}
	if envKey := strings.TrimSpace(os.Getenv("MYGO_UPDATER_PRIVATE_KEY")); envKey != "" {
		priv, err := hg.ParseEd25519PrivateKey(envKey)
		if err != nil {
			return nil, fmt.Errorf("invalid private key in MYGO_UPDATER_PRIVATE_KEY: %w", err)
		}
		return priv, nil
	}
	path, err := defaultUpdaterKeyPath()
	if err != nil {
		return nil, err
	}
	raw, err := readBoundedFile(path, 4096)
	if err != nil {
		return nil, fmt.Errorf("read default private key file %q (or set MYGO_UPDATER_PRIVATE_KEY / -key): %w", path, err)
	}
	priv, err := hg.ParseEd25519PrivateKey(string(raw))
	if err != nil {
		return nil, fmt.Errorf("invalid private key in %q: %w", path, err)
	}
	return priv, nil
}

func runVerifyR2(opts cliOptions, stdout io.Writer) error {
	pub, err := hg.ParseEd25519PublicKey(opts.pubKey)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), opts.timeout)
	defer cancel()

	hc := newHTTPClient(false, minDuration(opts.timeout, 15*time.Second))
	cfg, _, status, err := fetchRemoteConfig(ctx, hc, opts.configURL, pub)
	if err != nil {
		if status > 0 {
			return fmt.Errorf("verify %s (HTTP %d): %w", opts.configURL, status, err)
		}
		return fmt.Errorf("verify %s: %w", opts.configURL, err)
	}
	out, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	_, err = stdout.Write(append(out, '\n'))
	return err
}

func fetchRemoteConfig(ctx context.Context, hc *http.Client, rawURL string, pub ed25519.PublicKey) (hg.PlaybackConfig, []byte, int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return hg.PlaybackConfig{}, nil, 0, err
	}
	req.Header.Set("Cache-Control", "no-cache")
	req.Header.Set("Accept", "application/json")

	resp, err := hc.Do(req)
	if err != nil {
		return hg.PlaybackConfig{}, nil, 0, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return hg.PlaybackConfig{}, nil, resp.StatusCode, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxConfigBytes+1))
	if err != nil {
		return hg.PlaybackConfig{}, nil, resp.StatusCode, err
	}
	cfg, err := hg.VerifyPlaybackConfig(raw, pub)
	if err != nil {
		return hg.PlaybackConfig{}, nil, resp.StatusCode, err
	}
	return cfg, raw, resp.StatusCode, nil
}

func runHealthCheck(opts cliOptions, stdout, stderr io.Writer) bool {
	tmpDir, profileFile, err := prepareTempProfile(opts.profilePath)
	if err != nil {
		fmt.Fprintf(stderr, "hgdiag: %v\n", err)
		return false
	}
	defer os.RemoveAll(tmpDir)

	ctx, cancel := context.WithTimeout(context.Background(), opts.timeout)
	defer cancel()

	activeCfg := hg.DefaultPlaybackConfig()
	pub, pubErr := hg.ParseEd25519PublicKey(opts.pubKey)
	if pubErr != nil {
		fmt.Fprintf(stdout, "R2 config:   WARN invalid public key (%v) — using built-in defaults\n", pubErr)
	} else {
		r2Client := newHTTPClient(false, minDuration(opts.timeout, 10*time.Second))
		r2Cfg, raw, status, err := fetchRemoteConfig(ctx, r2Client, opts.configURL, pub)
		switch {
		case err == nil:
			activeCfg = r2Cfg
			_ = os.WriteFile(filepath.Join(tmpDir, "hg-playback-config.json"), raw, 0o600)
			fmt.Fprintf(stdout, "R2 config:   OK rev=%d routes=%s flags=%s status=%d ver=%s/%s\n",
				r2Cfg.Revision, formatRoutes(r2Cfg.Routes), r2Cfg.FlagsHex,
				r2Cfg.StatusValue(), r2Cfg.VersionName, r2Cfg.VersionCode)
		case status == http.StatusNotFound:
			fmt.Fprintf(stdout, "R2 config:   WARN HTTP 404 (not published yet) — using built-in defaults\n")
		default:
			fmt.Fprintf(stdout, "R2 config:   WARN %v — using built-in defaults\n", err)
		}
	}

	client, err := hg.New(hg.Config{
		ProfileDir:              tmpDir,
		Direct:                  opts.direct,
		PlaybackConfigURL:       opts.configURL,
		PlaybackConfigPublicKey: opts.pubKey,
	})
	if err != nil {
		fmt.Fprintf(stderr, "hgdiag: create client: %v\n", err)
		return false
	}

	controlOK := true
	episodeID := strings.TrimSpace(opts.epID)
	episodeContentType := 0

	page, err := client.Discover(ctx, "推荐", "")
	if err != nil {
		controlOK = false
		fmt.Fprintf(stdout, "Control:     FAIL Discover(推荐): %v\n", err)
	} else if len(page.Items) == 0 {
		controlOK = false
		fmt.Fprintf(stdout, "Control:     FAIL Discover(推荐): 0 series\n")
	} else {
		series := firstReleasedSeries(page.Items)
		eps, lerr := client.ListEpisodes(ctx, series.ID)
		if lerr != nil {
			controlOK = false
			fmt.Fprintf(stdout, "Control:     FAIL Discover=%d, ListEpisodes(%s): %v\n", len(page.Items), series.ID, lerr)
		} else {
			if len(eps) == 0 {
				controlOK = false
			}
			fmt.Fprintf(stdout, "Control:     OK Discover=%d, ListEpisodes(%s %q)=%d\n",
				len(page.Items), series.ID, truncate(series.Title, 24), len(eps))
			if episodeID == "" && len(eps) > 0 {
				episodeID = eps[0].ID
				episodeContentType = eps[0].ContentType
			}
		}
	}

	if episodeID == "" {
		episodeID = defaultFallbackEpisodeID
	}

	dev, devErr := loadOrRegisterDevice(ctx, profileFile, client)
	if devErr != nil {
		fmt.Fprintf(stdout, "Device:      FAIL %v\n", devErr)
		return false
	}
	fmt.Fprintf(stdout, "Target:      ep=%s direct=%v device=%s\n\n", episodeID, opts.direct, maskID(dev.DeviceID))

	hc := newHTTPClient(opts.direct, minDuration(opts.timeout, 15*time.Second))
	ctKey, idType := playbackContentParams(episodeContentType)
	prof := activeCfg.SignProfile()

	routes := []hg.PlaybackRoute{hg.RouteV5Player, hg.RouteV5, hg.RouteVideoTab, hg.RouteLegacy}
	tw := tabwriter.NewWriter(stdout, 0, 2, 2, ' ', 0)
	fmt.Fprintln(tw, "route\tHTTP\tlen\tServer\tServer-Timing\tX-Tt-Logid\tstreams\tkeyOK")

	v5PlayerEmpty200 := false
	for _, route := range routes {
		res := probeRoute(ctx, hc, dev, route, episodeID, ctKey, idType, activeCfg, prof, probeOptions{})
		if episodeContentType == 0 && res.BizCode == "101000" {
			if retry := probeRoute(ctx, hc, dev, route, episodeID, strconv.Itoa(hg.ContentTypePUGC), 1, activeCfg, prof, probeOptions{}); retry.Streams > 0 {
				res = retry
			}
		}
		if route == hg.RouteV5Player && res.HTTPStatus == http.StatusOK && res.BodyLen == 0 {
			v5PlayerEmpty200 = true
		}
		httpStr := formatHTTPStatus(res.HTTPStatus, res.Err)
		streamsStr := strconv.Itoa(res.Streams)
		if res.BizCode != "" {
			streamsStr = "code=" + res.BizCode
		}
		fmt.Fprintf(tw, "%s\t%s\t%d\t%s\t%s\t%s\t%s\t%s\n",
			route, httpStr, res.BodyLen, dashEmpty(res.Server), dashEmpty(res.ServerTiming),
			dashEmpty(res.LogID), streamsStr, dashEmpty(res.KeyOK))
	}
	_ = tw.Flush()
	fmt.Fprintln(stdout)

	resolveOK := false
	cdnOK := false
	pb, rerr := client.ResolvePlayback(ctx, episodeID)
	if rerr != nil {
		fmt.Fprintf(stdout, "Resolve:     FAIL %v\n", rerr)
	} else {
		resolveOK = len(hg.PlayableStreams(pb)) > 0
		keyInfo := "clear"
		if pb.Protected {
			if pb.KeyHex != "" {
				keyInfo = fmt.Sprintf("keyOK(%d hex)", len(pb.KeyHex))
			} else {
				keyInfo = "missing-key"
			}
		}
		fmt.Fprintf(stdout, "Resolve:     OK video_id=%s streams=%d %s duration=%s\n",
			dashEmpty(pb.VideoID), len(pb.Streams), keyInfo, pb.Duration)

		cdn := checkCDNRange(ctx, client.MediaClient(), pb)
		if cdn.Err != nil {
			fmt.Fprintf(stdout, "CDN 206:     FAIL %v\n", cdn.Err)
		} else if cdn.StatusCode != http.StatusPartialContent || cdn.BytesRead == 0 {
			fmt.Fprintf(stdout, "CDN 206:     FAIL HTTP %d (%d bytes, Content-Type=%s)\n",
				cdn.StatusCode, cdn.BytesRead, dashEmpty(cdn.ContentType))
		} else {
			cdnOK = true
			fmt.Fprintf(stdout, "CDN 206:     OK HTTP %d (%d bytes, Content-Type=%s, Content-Range=%s)\n",
				cdn.StatusCode, cdn.BytesRead, dashEmpty(cdn.ContentType), dashEmpty(cdn.ContentRange))
		}
	}

	if v5PlayerEmpty200 && !opts.noAblate {
		fmt.Fprintln(stdout)
		ablateCtx, ablateCancel := context.WithTimeout(context.Background(), opts.timeout)
		defer ablateCancel()
		runAblation(ablateCtx, stdout, dev, episodeID, ctKey, activeCfg, opts.timeout)
	}

	ok := controlOK && resolveOK && cdnOK
	if ok {
		fmt.Fprintln(stdout, "\nOverall:     PASS")
	} else {
		fmt.Fprintln(stdout, "\nOverall:     FAIL")
	}
	return ok
}

func runAblateMode(opts cliOptions, stdout, stderr io.Writer) error {
	tmpDir, profileFile, err := prepareTempProfile(opts.profilePath)
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmpDir)

	ctx, cancel := context.WithTimeout(context.Background(), opts.timeout)
	defer cancel()

	activeCfg := hg.DefaultPlaybackConfig()
	if pub, err := hg.ParseEd25519PublicKey(opts.pubKey); err == nil {
		r2Client := newHTTPClient(false, minDuration(opts.timeout, 10*time.Second))
		if r2Cfg, raw, _, err := fetchRemoteConfig(ctx, r2Client, opts.configURL, pub); err == nil {
			activeCfg = r2Cfg
			_ = os.WriteFile(filepath.Join(tmpDir, "hg-playback-config.json"), raw, 0o600)
		}
	}

	client, err := hg.New(hg.Config{
		ProfileDir:              tmpDir,
		Direct:                  opts.direct,
		PlaybackConfigURL:       opts.configURL,
		PlaybackConfigPublicKey: opts.pubKey,
	})
	if err != nil {
		return err
	}

	episodeID := strings.TrimSpace(opts.epID)
	episodeContentType := 0
	if episodeID == "" {
		if page, err := client.Discover(ctx, "推荐", ""); err == nil && len(page.Items) > 0 {
			series := firstReleasedSeries(page.Items)
			if eps, err := client.ListEpisodes(ctx, series.ID); err == nil && len(eps) > 0 {
				episodeID = eps[0].ID
				episodeContentType = eps[0].ContentType
			}
		}
	}
	if episodeID == "" {
		episodeID = defaultFallbackEpisodeID
	}

	dev, err := loadOrRegisterDevice(ctx, profileFile, client)
	if err != nil {
		return err
	}

	ctKey, _ := playbackContentParams(episodeContentType)
	fmt.Fprintf(stdout, "Target:      ep=%s device=%s\n\n", episodeID, maskID(dev.DeviceID))
	runAblation(ctx, stdout, dev, episodeID, ctKey, activeCfg, opts.timeout)
	return nil
}

type ablationCase struct {
	Name      string
	Prof      hgsign.SignProfile
	Opts      probeOptions
	UseProxy  bool
	ExtraNote string
}

func runAblation(ctx context.Context, w io.Writer, dev *sdk.DeviceProfile, episodeID, ctKey string, cfg hg.PlaybackConfig, timeout time.Duration) bool {
	perReq := minDuration(timeout, 15*time.Second)
	directClient := newHTTPClient(true, perReq)
	proxyClient := newHTTPClient(false, perReq)

	proxyNote := describeEnvProxy(accountAPIBase + cfg.PathFor(hg.RouteV5Player))

	fmt.Fprintf(w, "v5_player ablation (%s)\n", cfg.PathFor(hg.RouteV5Player))
	fmt.Fprintf(w, "Baseline: flags=0000 status=369 emulator=false x-medusa=kept install_ms=anchor json=default ver=%s/%s transport=direct\n\n",
		defaultVersionName, defaultVersionCode)

	tw := tabwriter.NewWriter(w, 0, 2, 2, ' ', 0)
	fmt.Fprintln(tw, "knob\tHTTP\tlen\tstreams\tkeyOK\tServer-Timing\tX-Tt-Logid\teffect")

	runCase := func(c ablationCase) routeResult {
		hc := directClient
		if c.UseProxy {
			hc = proxyClient
		}
		probeCfg := cfg
		probeCfg.VersionCode = cmp.Or(c.Opts.versionCode, defaultVersionCode)
		probeCfg.VersionName = cmp.Or(c.Opts.versionName, defaultVersionName)
		return probeRoute(ctx, hc, dev, hg.RouteV5Player, episodeID, ctKey, 0, probeCfg, c.Prof, c.Opts)
	}

	baseCase := ablationCase{
		Name: "flags=0000 (baseline)",
		Prof: hgsign.DefaultPlaybackProfile(),
	}
	baseRes := runCase(baseCase)
	if baseRes.BizCode == "101000" && ctKey != strconv.Itoa(hg.ContentTypePUGC) {
		ctKey = strconv.Itoa(hg.ContentTypePUGC)
		baseRes = runCase(baseCase)
	}
	baseEmpty200 := baseRes.HTTPStatus == http.StatusOK && baseRes.BodyLen == 0
	baseOK := baseRes.HTTPStatus == http.StatusOK && baseRes.BodyLen > 0

	var flipped []string
	var regressed []string

	printRow := func(c ablationCase, res routeResult, isBase bool) {
		var effect string
		switch {
		case isBase && baseOK:
			effect = "BASELINE OK"
		case isBase && baseEmpty200:
			effect = "BASELINE EMPTY-200"
		case isBase:
			effect = "BASELINE ERR"
		case baseEmpty200 && res.HTTPStatus == http.StatusOK && res.BodyLen > 0:
			effect = "FLIPPED -> NON-EMPTY"
			flipped = append(flipped, c.Name)
		case baseOK && res.HTTPStatus == http.StatusOK && res.BodyLen == 0:
			effect = "REGRESSED -> EMPTY-200"
			regressed = append(regressed, c.Name)
		case res.HTTPStatus == http.StatusOK && res.BodyLen == 0:
			effect = "empty-200"
		case res.HTTPStatus == http.StatusOK && res.BodyLen > 0:
			effect = "ok"
		default:
			effect = "err"
		}
		if c.ExtraNote != "" {
			effect += " " + c.ExtraNote
		}
		streamsStr := strconv.Itoa(res.Streams)
		if res.BizCode != "" {
			streamsStr = "code=" + res.BizCode
		}
		fmt.Fprintf(tw, "%s\t%s\t%d\t%s\t%s\t%s\t%s\t%s\n",
			c.Name, formatHTTPStatus(res.HTTPStatus, res.Err), res.BodyLen, streamsStr,
			dashEmpty(res.KeyOK), dashEmpty(res.ServerTiming), dashEmpty(res.LogID), effect)
	}

	printRow(baseCase, baseRes, true)

	cases := []ablationCase{
		{Name: "flags=0405", Prof: profileWithFlags(0x04, 0x05)},
		{Name: "flags=0404", Prof: profileWithFlags(0x04, 0x04)},
		{Name: "flags=0400", Prof: profileWithFlags(0x04, 0x00)},
		{Name: "flags=0800", Prof: profileWithFlags(0x08, 0x00)},
	}
	if !baseOK {
		for bit := 0; bit < 16; bit++ {
			var b0, b1 byte
			if bit < 8 {
				b0 = 1 << uint(bit)
			} else {
				b1 = 1 << uint(bit-8)
			}
			cases = append(cases, ablationCase{
				Name: fmt.Sprintf("flags=bit%02d (%02x%02x)", bit, b0, b1),
				Prof: profileWithFlags(b0, b1),
			})
		}
	}

	status377 := int64(377)
	status0 := int64(0)

	emuTrueProf := hgsign.DefaultPlaybackProfile()
	emuTrueProf.Emulator = true

	freshInstallProf := hgsign.DefaultPlaybackProfile()
	freshInstallProf.InstallMs = time.Now().Add(-48 * time.Hour).UnixMilli()

	randJSONProf := hgsign.DefaultPlaybackProfile()
	randJSONProf.EnvOverride = func(env hgsign.MedusaEnv) hgsign.MedusaEnv {
		env.UnH = int64(mrand.Uint32() | 0x40000000)
		env.Fkd = int64(mrand.Uint32() | 0x40000000)
		env.Pd = int64(mrand.Uint32() | 0x40000000)
		return env
	}

	cases = append(cases,
		ablationCase{Name: "status=377 (vs 369)", Prof: hgsign.SignProfile{Status: &status377}},
		ablationCase{Name: "status=0 (vs 369)", Prof: hgsign.SignProfile{Status: &status0}},
		ablationCase{Name: "emulator=true (vs false)", Prof: emuTrueProf},
		ablationCase{Name: "x-medusa=removed (vs kept)", Prof: hgsign.DefaultPlaybackProfile(), Opts: probeOptions{removeMedusa: true}},
		ablationCase{Name: "install_ms=fresh(-48h) (vs anchor)", Prof: freshInstallProf},
		ablationCase{Name: "medusa_json=random (vs default)", Prof: randJSONProf},
		ablationCase{Name: "version=" + altVersionName + "/" + altVersionCode + " (vs " + defaultVersionName + ")", Prof: hgsign.DefaultPlaybackProfile(), Opts: probeOptions{versionCode: altVersionCode, versionName: altVersionName}},
		ablationCase{Name: "transport=proxy (vs direct)", Prof: hgsign.DefaultPlaybackProfile(), UseProxy: true, ExtraNote: proxyNote},
	)

	for _, c := range cases {
		if ctx.Err() != nil {
			break
		}
		res := runCase(c)
		printRow(c, res, false)
	}
	_ = tw.Flush()

	if baseEmpty200 {
		if len(flipped) > 0 {
			fmt.Fprintf(w, "\nAblation verdict: flipped empty-200 -> non-empty: %s\n", strings.Join(flipped, ", "))
		} else {
			fmt.Fprintln(w, "\nAblation verdict: no single tested knob flipped empty-200 back to non-empty")
		}
	} else if baseOK {
		if len(regressed) > 0 {
			fmt.Fprintf(w, "\nAblation verdict: baseline OK; knobs causing empty-200: %s\n", strings.Join(regressed, ", "))
		} else {
			fmt.Fprintln(w, "\nAblation verdict: baseline OK; no tested knob caused empty-200")
		}
	}
	return baseOK
}

func profileWithFlags(b0, b1 byte) hgsign.SignProfile {
	prof := hgsign.DefaultPlaybackProfile()
	prof.Flags[0] = b0
	prof.Flags[1] = b1
	return prof
}

type probeOptions struct {
	removeMedusa bool
	versionCode  string
	versionName  string
}

type routeResult struct {
	HTTPStatus   int
	BodyLen      int
	Server       string
	ServerTiming string
	LogID        string
	Streams      int
	KeyOK        string
	BizCode      string
	Err          error
}

func probeRoute(
	ctx context.Context,
	hc *http.Client,
	dev *sdk.DeviceProfile,
	route hg.PlaybackRoute,
	episodeID, ctKey string,
	idType int,
	cfg hg.PlaybackConfig,
	prof hgsign.SignProfile,
	opts probeOptions,
) routeResult {
	path := cfg.PathFor(route)
	if path == "" {
		return routeResult{Err: fmt.Errorf("unsupported route %q", route)}
	}
	versionCode := cmp.Or(opts.versionCode, cfg.VersionCode, defaultVersionCode)
	versionName := cmp.Or(opts.versionName, cfg.VersionName, defaultVersionName)
	now := time.Now().UnixMilli()

	var (
		method    string
		query     string
		headers   map[string]string
		bodyBytes []byte
		gzipped   bool
		err       error
	)

	switch route {
	case hg.RouteV5Player, hg.RouteV5:
		method = http.MethodPost
		rawJSON, merr := json.Marshal(map[string]any{
			"biz_param": map[string]any{
				"detail_page_version":       0,
				"device_level":              cfg.DeviceLevelValue(),
				"disable_digg_stat":         false,
				"disable_video_relate_book": false,
				"need_all_video_definition": true,
				"need_mp4_align":            false,
				"use_os_player":             false,
				"use_server_dns":            false,
				"video_platform":            1024,
			},
			"mixed_video_id_map": map[string][]string{ctKey: {episodeID}},
			"dr_scene":           "player",
		})
		if merr != nil {
			return routeResult{Err: merr}
		}
		bodyBytes, err = gzipBytes(rawJSON)
		if err != nil {
			return routeResult{Err: err}
		}
		gzipped = true
		query, headers, err = hgsign.SignPlaybackV5(playbackV5Pairs(dev, versionCode, versionName), now, bodyBytes, prof, nil)
		if err != nil {
			return routeResult{Err: err}
		}

	case hg.RouteVideoTab:
		method = http.MethodGet
		pairs := playbackVideoTabPairs(dev, episodeID, strconv.Itoa(idType), cfg, versionCode, versionName)
		query, headers, err = hgsign.SignPlaybackV5(pairs, now, nil, prof, nil)
		if err != nil {
			return routeResult{Err: err}
		}

	case hg.RouteLegacy:
		method = http.MethodPost
		bodyBytes, err = json.Marshal(map[string]any{
			"video_id": episodeID,
			"biz_param": map[string]any{
				"video_id_type":             idType,
				"need_all_video_definition": true,
				"video_platform":            3,
			},
		})
		if err != nil {
			return routeResult{Err: err}
		}
		pairs := playbackLegacyPairs(dev, versionCode, versionName)
		query, headers = hgsign.SignPlaybackLegacy(path, pairs, now, dev.DeviceID, versionName, bodyBytes, prof, nil)

	default:
		return routeResult{Err: fmt.Errorf("unsupported route %q", route)}
	}

	var bodyReader io.Reader
	if bodyBytes != nil {
		bodyReader = bytes.NewReader(bodyBytes)
	}
	req, err := http.NewRequestWithContext(ctx, method, accountAPIBase+path+"?"+query, bodyReader)
	if err != nil {
		return routeResult{Err: err}
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	if opts.removeMedusa {
		req.Header.Del("x-medusa")
	}

	d := deviceModel(dev)
	req.Header.Set("User-Agent", fmt.Sprintf("%s/%s (Linux; U; Android %s; zh_CN; %s; Build/%s; Cronet/TTNetVersion:8d40f833 2026-03-03 QuicVersion:21ac1950 2025-11-18)",
		appPackage, versionCode, d.OSVersion, d.Model, d.Build))
	if req.Header.Get("Accept") == "" {
		req.Header.Set("Accept", "application/json; charset=utf-8,application/x-protobuf")
	}
	if req.Header.Get("x-xs-from-web") == "" {
		req.Header.Set("x-xs-from-web", "0")
	}
	if gzipped {
		req.Header.Set("Content-Encoding", "gzip")
	}
	req.Header.Set("x-ss-dp", appAID)
	req.Header.Set("lc", "101")
	req.Header.Set("x-reading-request", strconv.FormatInt(now, 10)+"-"+strconv.FormatInt(int64(mrand.Int32()), 10))
	req.Header.Del("Cookie")
	req.Header.Del("x-tt-token")
	req.Header.Del("Authorization")

	resp, err := hc.Do(req)
	if err != nil {
		return routeResult{Err: err}
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	res := routeResult{
		HTTPStatus:   resp.StatusCode,
		BodyLen:      len(raw),
		Server:       strings.TrimSpace(resp.Header.Get("Server")),
		ServerTiming: strings.TrimSpace(resp.Header.Get("Server-Timing")),
		LogID:        strings.TrimSpace(resp.Header.Get("X-Tt-Logid")),
		KeyOK:        "-",
		Err:          err,
	}
	if err != nil || resp.StatusCode != http.StatusOK || len(bytes.TrimSpace(raw)) == 0 {
		return res
	}

	parseCT := ctKey
	if route == hg.RouteLegacy {
		parseCT = ""
	}
	res.Streams, res.KeyOK, res.BizCode = inspectPlaybackPayload(raw, parseCT, episodeID)
	return res
}

func inspectPlaybackPayload(raw []byte, ctKey, episodeID string) (streams int, keyOK string, bizCode string) {
	var env struct {
		Code json.RawMessage            `json:"code"`
		Data map[string]json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return 0, "-", ""
	}
	if code := strings.Trim(string(bytes.TrimSpace(env.Code)), `"`); code != "" && code != "0" {
		return 0, "-", code
	}

	entry := env.Data
	if vmd, ok := entry["video_model_data"]; ok && nonEmptyJSON(vmd) != nil {
		var nested map[string]json.RawMessage
		if json.Unmarshal(vmd, &nested) == nil {
			entry = nested
		}
	}
	if ctKey != "" {
		if group, ok := entry[ctKey]; ok && nonEmptyJSON(group) != nil {
			var grouped map[string]json.RawMessage
			if json.Unmarshal(group, &grouped) == nil {
				entry = grouped
			}
		}
	}
	if _, ok := entry["video_model"]; !ok {
		row, ok := entry[episodeID]
		if !ok {
			return 0, "-", ""
		}
		var selected map[string]json.RawMessage
		if json.Unmarshal(row, &selected) != nil {
			return 0, "-", ""
		}
		entry = selected
	}

	vmBytes := unwrapVideoModel(entry["video_model"])
	if len(vmBytes) == 0 {
		return 0, "-", ""
	}
	var vm struct {
		VideoList json.RawMessage `json:"video_list"`
		Dynamic   json.RawMessage `json:"dynamic_video"`
	}
	if json.Unmarshal(vmBytes, &vm) != nil {
		return 0, "-", ""
	}

	items := parseVideoItems(vm.VideoList)
	if len(items) == 0 && nonEmptyJSON(vm.Dynamic) != nil {
		var dyn struct {
			VideoList []diagVideoItem `json:"dynamic_video_list"`
		}
		if json.Unmarshal(vm.Dynamic, &dyn) == nil {
			items = dyn.VideoList
		}
	}

	protected := 0
	var wrappedKey string
	for _, it := range items {
		if strings.TrimSpace(it.MainURL) == "" &&
			strings.TrimSpace(it.BackupURL) == "" &&
			strings.TrimSpace(it.BackupURL1) == "" &&
			strings.TrimSpace(it.BackupURL2) == "" {
			continue
		}
		streams++
		if it.isProtected() {
			protected++
		}
		if wrappedKey == "" {
			wrappedKey = it.wrappedKey()
		}
	}
	if streams == 0 {
		return 0, "-", ""
	}
	if protected == 0 {
		return streams, "clear", ""
	}
	if wrappedKey == "" {
		return streams, "no", ""
	}
	key, err := sdk.ContentKey(&model.Playback{Protected: true, KeyMaterial: wrappedKey})
	if err != nil || key.Hex == "" {
		return streams, "no", ""
	}
	return streams, "yes", ""
}

type diagVideoItem struct {
	MainURL     string          `json:"main_url"`
	BackupURL   string          `json:"backup_url"`
	BackupURL1  string          `json:"backup_url_1"`
	BackupURL2  string          `json:"backup_url_2"`
	Encrypt     json.RawMessage `json:"encrypt"`
	EncryptInfo json.RawMessage `json:"encrypt_info"`
	SpadeA      string          `json:"spade_a"`
	Kid         string          `json:"kid"`
	Encryption  string          `json:"encryption_method"`
}

func (it diagVideoItem) wrappedKey() string {
	if raw := nonEmptyJSON(it.EncryptInfo); raw != nil && raw[0] == '{' {
		var info struct {
			SpadeA string `json:"spade_a"`
		}
		if json.Unmarshal(raw, &info) == nil && strings.TrimSpace(info.SpadeA) != "" {
			return strings.TrimSpace(info.SpadeA)
		}
	}
	return strings.TrimSpace(it.SpadeA)
}

func (it diagVideoItem) isProtected() bool {
	if raw := nonEmptyJSON(it.EncryptInfo); raw != nil {
		if raw[0] != '{' {
			return true
		}
		var info struct {
			Encrypt bool   `json:"encrypt"`
			Method  string `json:"encryption_method"`
			Kid     string `json:"kid"`
			SpadeA  string `json:"spade_a"`
		}
		if json.Unmarshal(raw, &info) == nil {
			if info.Encrypt || strings.TrimSpace(info.Method) != "" || info.Kid != "" || info.SpadeA != "" {
				return true
			}
		}
	}
	if it.SpadeA != "" || it.Kid != "" || strings.TrimSpace(it.Encryption) != "" {
		return true
	}
	b := nonEmptyJSON(it.Encrypt)
	return b != nil && string(b) != "false" && string(b) != "0"
}

func unwrapVideoModel(raw json.RawMessage) []byte {
	b := bytes.TrimSpace(raw)
	if len(b) > 0 && b[0] == '"' {
		var s string
		if json.Unmarshal(b, &s) != nil {
			return nil
		}
		b = bytes.TrimSpace([]byte(s))
	}
	if len(b) == 0 || b[0] != '{' {
		return nil
	}
	return b
}

func parseVideoItems(raw json.RawMessage) []diagVideoItem {
	b := nonEmptyJSON(raw)
	if b == nil {
		return nil
	}
	var list []diagVideoItem
	if json.Unmarshal(b, &list) == nil {
		return list
	}
	var byKey map[string]diagVideoItem
	if json.Unmarshal(b, &byKey) != nil {
		return nil
	}
	keys := make([]string, 0, len(byKey))
	for k := range byKey {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]diagVideoItem, 0, len(keys))
	for _, k := range keys {
		out = append(out, byKey[k])
	}
	return out
}

func nonEmptyJSON(raw json.RawMessage) json.RawMessage {
	b := bytes.TrimSpace(raw)
	switch string(b) {
	case "", "null", `""`, "{}", "[]":
		return nil
	}
	return b
}

type cdnResult struct {
	StatusCode   int
	BytesRead    int
	ContentType  string
	ContentRange string
	Err          error
}

func checkCDNRange(ctx context.Context, hc *http.Client, pb hg.Playback) cdnResult {
	streams := hg.OrderedStreams(pb, "", true)
	if len(streams) == 0 {
		return cdnResult{Err: errors.New("no playable stream URL")}
	}
	streamURL := strings.TrimSpace(streams[0].URL)
	if streamURL == "" {
		streamURL = strings.TrimSpace(streams[0].BackupURL)
	}
	if streamURL == "" {
		return cdnResult{Err: errors.New("empty stream URL")}
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, streamURL, nil)
	if err != nil {
		return cdnResult{Err: err}
	}
	req.Header.Set("Range", "bytes=0-63")
	resp, err := hc.Do(req)
	if err != nil {
		return cdnResult{Err: err}
	}
	defer resp.Body.Close()

	buf, err := io.ReadAll(io.LimitReader(resp.Body, 64))
	return cdnResult{
		StatusCode:   resp.StatusCode,
		BytesRead:    len(buf),
		ContentType:  strings.TrimSpace(resp.Header.Get("Content-Type")),
		ContentRange: strings.TrimSpace(resp.Header.Get("Content-Range")),
		Err:          err,
	}
}

func prepareTempProfile(profileFlag string) (tmpDir, profileFile string, err error) {
	tmpDir, err = os.MkdirTemp("", "hgdiag-*")
	if err != nil {
		return "", "", fmt.Errorf("create temp profile dir: %w", err)
	}
	profileFile = filepath.Join(tmpDir, "hongguo-device.json")

	src := strings.TrimSpace(profileFlag)
	if src == "" {
		return tmpDir, profileFile, nil
	}
	info, err := os.Stat(src)
	if err != nil {
		_ = os.RemoveAll(tmpDir)
		return "", "", fmt.Errorf("stat -profile %q: %w", src, err)
	}
	if info.IsDir() {
		src = filepath.Join(src, "hongguo-device.json")
	}
	raw, err := readBoundedFile(src, 1<<20)
	if err != nil {
		_ = os.RemoveAll(tmpDir)
		return "", "", fmt.Errorf("read -profile %q: %w", src, err)
	}
	if err := os.WriteFile(profileFile, raw, 0o600); err != nil {
		_ = os.RemoveAll(tmpDir)
		return "", "", fmt.Errorf("copy profile to temp dir: %w", err)
	}
	return tmpDir, profileFile, nil
}

func loadOrRegisterDevice(ctx context.Context, profileFile string, client *hg.Client) (*sdk.DeviceProfile, error) {
	store := filestore.New(profileFile)
	dev, err := store.Load(ctx)
	if err == nil && dev != nil && dev.DeviceID != "" && dev.InstallID != "" {
		return dev, nil
	}
	_, regErr := client.Discover(ctx, "推荐", "")
	dev, err = store.Load(ctx)
	if err == nil && dev != nil && dev.DeviceID != "" && dev.InstallID != "" {
		return dev, nil
	}
	if regErr != nil {
		return nil, fmt.Errorf("anonymous device registration failed: %w", regErr)
	}
	if err != nil {
		return nil, fmt.Errorf("load registered device profile: %w", err)
	}
	return nil, errors.New("anonymous device registration produced empty device_id/install_id")
}

func deviceModel(dev *sdk.DeviceProfile) model.Device {
	var d model.Device
	if dev != nil && dev.Device != nil {
		d = *dev.Device
	}
	return d.OrDefault()
}

func playbackV5Pairs(dev *sdk.DeviceProfile, versionCode, versionName string) [][2]string {
	d := deviceModel(dev)
	kind, pad := "phone", "0"
	if d.Pad {
		kind, pad = "pad", "1"
	}
	return [][2]string{
		{"device_platform", "android"},
		{"os", "android"},
		{"ssmix", "a"},
		{"_rticket", ""},
		{"cdid", dev.CDID},
		{"channel", d.Channel},
		{"aid", appAID},
		{"app_name", appName},
		{"version_code", versionCode},
		{"version_name", versionName},
		{"manifest_version_code", versionCode},
		{"update_version_code", versionCode},
		{"resolution", d.Resolution},
		{"dpi", strconv.Itoa(d.DPI)},
		{"device_type", d.Model},
		{"device_brand", d.Brand},
		{"language", "zh"},
		{"os_api", strconv.Itoa(d.OSAPI)},
		{"os_version", d.OSVersion},
		{"ac", "wifi"},
		{"host_abi", "arm64-v8a"},
		{"dragon_device_type", kind},
		{"pv_player", versionCode},
		{"compliance_status", "0"},
		{"need_personal_recommend", "1"},
		{"player_so_load", "1"},
		{"is_android_pad_screen", pad},
		{"iid", dev.InstallID},
		{"device_id", dev.DeviceID},
	}
}

func playbackVideoTabPairs(dev *sdk.DeviceProfile, episodeID, idType string, cfg hg.PlaybackConfig, versionCode, versionName string) [][2]string {
	d := deviceModel(dev)
	return [][2]string{
		{"aid", appAID},
		{"app_name", appName},
		{"version_code", versionCode},
		{"version_name", versionName},
		{"channel", d.Channel},
		{"device_platform", "android"},
		{"device_type", d.Model},
		{"os_version", d.OSVersion},
		{"update_version_code", versionCode},
		{"iid", dev.InstallID},
		{"cdid", dev.CDID},
		{"device_id", dev.DeviceID},
		{"video_id", episodeID},
		{"video_id_type", idType},
		{"device_level", strconv.Itoa(cfg.DeviceLevelValue())},
		{"need_all_video_definition", "1"},
		{"need_mp4_align", "0"},
		{"use_os_player", "0"},
		{"video_platform", "1024"},
		{"source", "0"},
		{"from_video_id", ""},
	}
}

func playbackLegacyPairs(dev *sdk.DeviceProfile, versionCode, versionName string) [][2]string {
	d := deviceModel(dev)
	kind, pad := "phone", "0"
	if d.Pad {
		kind, pad = "pad", "1"
	}
	return [][2]string{
		{"iid", dev.InstallID},
		{"device_id", dev.DeviceID},
		{"ac", "wifi"},
		{"channel", d.Channel},
		{"aid", appAID},
		{"app_name", appName},
		{"cdid", dev.CDID},
		{"version_code", versionCode},
		{"version_name", versionName},
		{"device_platform", "android"},
		{"os", "android"},
		{"ssmix", "a"},
		{"device_type", d.Model},
		{"device_brand", d.Brand},
		{"language", "zh"},
		{"os_api", strconv.Itoa(d.OSAPI)},
		{"os_version", d.OSVersion},
		{"manifest_version_code", versionCode},
		{"resolution", d.Resolution},
		{"dpi", strconv.Itoa(d.DPI)},
		{"update_version_code", versionCode},
		{"host_abi", "arm64-v8a"},
		{"dragon_device_type", kind},
		{"pv_player", versionCode},
		{"compliance_status", "0"},
		{"need_personal_recommend", "1"},
		{"player_so_load", "1"},
		{"is_android_pad_screen", pad},
		{"openudid", dev.OpenUDID},
	}
}

func playbackContentParams(contentType int) (ctKey string, idType int) {
	if contentType == hg.ContentTypePUGC {
		return strconv.Itoa(hg.ContentTypePUGC), 1
	}
	if contentType > 0 {
		return strconv.Itoa(contentType), 0
	}
	return strconv.Itoa(hg.ContentTypeMotionComic), 0
}

func newHTTPClient(direct bool, timeout time.Duration) *http.Client {
	var tr *http.Transport
	if dt, ok := http.DefaultTransport.(*http.Transport); ok && dt != nil {
		tr = dt.Clone()
	} else {
		tr = &http.Transport{}
	}
	if direct {
		tr.Proxy = nil
	} else {
		tr.Proxy = func(r *http.Request) (*url.URL, error) {
			return httpproxy.FromEnvironment().ProxyFunc()(r.URL)
		}
	}
	return &http.Client{Timeout: timeout, Transport: tr}
}

func describeEnvProxy(targetURL string) string {
	u, err := url.Parse(targetURL)
	if err != nil {
		return ""
	}
	pu, err := httpproxy.FromEnvironment().ProxyFunc()(u)
	if err != nil || pu == nil {
		return "(no env proxy)"
	}
	return fmt.Sprintf("(via %s://%s)", pu.Scheme, pu.Host)
}

func gzipBytes(src []byte) ([]byte, error) {
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	if _, err := zw.Write(src); err != nil {
		_ = zw.Close()
		return nil, err
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func readBoundedFile(path string, maxBytes int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, maxBytes))
}

func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".hgdiag-*")
	if err != nil {
		return err
	}
	tmpName := f.Name()
	defer os.Remove(tmpName)
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Chmod(perm); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, path)
}

func formatRoutes(routes []hg.PlaybackRoute) string {
	parts := make([]string, len(routes))
	for i, r := range routes {
		parts[i] = string(r)
	}
	return strings.Join(parts, ",")
}

func formatHTTPStatus(code int, err error) string {
	if code > 0 {
		return strconv.Itoa(code)
	}
	if err != nil {
		return "ERR"
	}
	return "-"
}

func dashEmpty(s string) string {
	if strings.TrimSpace(s) == "" {
		return "-"
	}
	return s
}

func maskID(id string) string {
	if len(id) <= 8 {
		return id
	}
	return id[:4] + "..." + id[len(id)-4:]
}

func truncate(s string, maxRunes int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) <= maxRunes {
		return string(r)
	}
	return string(r[:maxRunes-1]) + "…"
}

func firstReleasedSeries(items []hg.Series) hg.Series {
	for _, s := range items {
		if !s.IsUpcoming() {
			return s
		}
	}
	return items[0]
}

func minDuration(a, b time.Duration) time.Duration {
	if a < b {
		return a
	}
	return b
}
