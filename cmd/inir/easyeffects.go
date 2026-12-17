package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var eqFrequencies = [...]int{32, 64, 125, 250, 500, 1000, 2000, 4000, 8000, 16000}
var eqPresets = map[string][10]int{
	"Flat": {}, "Bass": {5, 7, 5, 2, 1, 0, 0, 0, 1, 2},
	"Treble":  {-2, -1, 0, 1, 2, 3, 4, 5, 6, 6},
	"Vocal":   {-2, -1, 1, 3, 5, 5, 4, 2, 1, 0},
	"Pop":     {2, 4, 2, 0, 1, 2, 4, 2, 1, 2},
	"Rock":    {5, 4, 2, -1, -2, -1, 2, 4, 5, 6},
	"Jazz":    {3, 3, 1, 1, 1, 1, 2, 1, 2, 3},
	"Classic": {0, 1, 2, 2, 2, 2, 1, 2, 3, 4},
}
var eqDecimal = regexp.MustCompile(`^-?[0-9]+(\.[0-9]+)?$`)
var eqUnsigned = regexp.MustCompile(`^[0-9]+$`)

type eqBand struct {
	Index     int     `json:"index"`
	Frequency float64 `json:"frequency"`
	Gain      float64 `json:"gain"`
}
type eqState struct {
	ServerAvailable bool     `json:"serverAvailable"`
	PluginAvailable bool     `json:"pluginAvailable"`
	Supported       bool     `json:"supported"`
	InstanceID      *int     `json:"instanceId,omitempty"`
	NumBands        int      `json:"numBands"`
	SplitChannels   bool     `json:"splitChannels"`
	Bypassed        *bool    `json:"bypassed"`
	Bands           []eqBand `json:"bands"`
	Error           string   `json:"error"`
}

type eqClient struct {
	socket       string
	configs      []string
	presetDir    string
	lspAvailable bool
	instance     int
	forced       string
}

func eqEnv(name, fallback string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return fallback
}

func newEQClient() *eqClient {
	home, _ := os.UserHomeDir()
	flatpak := filepath.Join(home, ".var/app/com.github.wwmm.easyeffects")
	nativeConfig := filepath.Join(eqEnv("XDG_CONFIG_HOME", filepath.Join(home, ".config")), "easyeffects/db/easyeffectsrc")
	flatpakConfig := filepath.Join(flatpak, "config/easyeffects/db/easyeffectsrc")
	c := &eqClient{
		socket:       eqEnv("EASYEFFECTS_SERVER_SOCKET", filepath.Join(eqEnv("XDG_RUNTIME_DIR", fmt.Sprintf("/run/user/%d", os.Getuid())), "EasyEffectsServer")),
		configs:      []string{nativeConfig, flatpakConfig},
		presetDir:    filepath.Join(eqEnv("XDG_DATA_HOME", filepath.Join(home, ".local/share")), "easyeffects/output"),
		lspAvailable: true, instance: -1, forced: os.Getenv("EASYEFFECTS_EQUALIZER_INSTANCE"),
	}
	pid, err := exec.Command("pgrep", "-n", "-x", "easyeffects").Output()
	if err != nil || !eqUnsigned.MatchString(strings.TrimSpace(string(pid))) {
		return c
	}
	proc := filepath.Join("/proc", strings.TrimSpace(string(pid)))
	env, _ := os.ReadFile(filepath.Join(proc, "environ"))
	var lv2 string
	for _, entry := range bytes.Split(env, []byte{0}) {
		if string(entry) == "FLATPAK_ID=com.github.wwmm.easyeffects" {
			c.configs = []string{flatpakConfig, nativeConfig}
			c.presetDir = filepath.Join(flatpak, "data/easyeffects/output")
		}
		if v, ok := strings.CutPrefix(string(entry), "LV2_PATH="); ok {
			lv2 = v
		}
	}
	if _, err := os.Readlink(filepath.Join(proc, "exe")); err != nil {
		return c
	}
	c.lspAvailable = false
	paths := []string{"/usr/lib/lv2", "/usr/lib64/lv2", "/usr/local/lib/lv2", "/usr/local/lib64/lv2", "/app/lib/lv2", "/app/lib64/lv2"}
	paths = append(paths, filepath.SplitList(lv2)...)
	for _, dir := range paths {
		if dir == "" {
			continue
		}
		if matches, _ := filepath.Glob(filepath.Join(proc, "root", dir, "lsp*.lv2")); len(matches) > 0 {
			c.lspAvailable = true
			break
		}
	}
	return c
}

// One newline-terminated request per Unix connection, using the same
// one-second response deadline as the previous socat implementation.
func (c *eqClient) send(command string) string {
	reply, _ := c.exchange(command)
	return reply
}

func (c *eqClient) exchange(command string) (string, error) {
	conn, err := net.DialTimeout("unix", c.socket, time.Second)
	if err != nil {
		return "", err
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(time.Second))
	if _, err := io.WriteString(conn, command+"\n"); err != nil {
		return "", err
	}
	if unix, ok := conn.(*net.UnixConn); ok {
		_ = unix.CloseWrite()
	}
	data, err := io.ReadAll(io.LimitReader(conn, 65536))
	if err != nil {
		return "", err
	}
	text := strings.TrimRight(strings.ReplaceAll(string(data), "\r", ""), "\n")
	if pos := strings.LastIndexByte(text, '\n'); pos >= 0 {
		text = text[pos+1:]
	}
	return text, nil
}

func eqPlugins(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	s := bufio.NewScanner(f)
	output, found := false, false
	for s.Scan() {
		line := strings.TrimSuffix(s.Text(), "\r")
		if strings.HasPrefix(line, "[") {
			output = line == "[StreamOutputs]"
			found = found || output
			continue
		}
		if output {
			if v, ok := strings.CutPrefix(line, "plugins="); ok {
				return v, nil
			}
		}
	}
	if err := s.Err(); err != nil {
		return "", err
	}
	if !found {
		return "", fmt.Errorf("output pipeline not found")
	}
	return "", nil
}

func eqInteger(s string) (int, bool) {
	n, err := strconv.Atoi(s)
	return n, err == nil && eqUnsigned.MatchString(s)
}
func eqNumber(s string) (float64, bool) {
	n, err := strconv.ParseFloat(s, 64)
	return n, err == nil && eqDecimal.MatchString(s) && !math.IsInf(n, 0) && !math.IsNaN(n)
}
func eqBool(s string) bool  { return s == "true" || s == "1" }
func eqError(s string) bool { return strings.HasPrefix(s, "error_") || s == "" }

func (c *eqClient) find() bool {
	if c.instance >= 0 {
		return true
	}
	seen := map[int]bool{}
	probe := func(s string) bool {
		id, ok := eqInteger(s)
		if !ok || seen[id] {
			return false
		}
		seen[id] = true
		if _, ok := eqInteger(c.send(fmt.Sprintf("get_property:output:equalizer:%d:numBands", id))); !ok {
			return false
		}
		c.instance = id
		return true
	}
	if probe(c.forced) {
		return true
	}
	for _, path := range c.configs {
		plugins, _ := eqPlugins(path)
		for _, token := range strings.Split(plugins, ",") {
			token = strings.Join(strings.Fields(token), "")
			if id, ok := strings.CutPrefix(token, "equalizer#"); ok && probe(id) {
				return true
			}
		}
	}
	for i := 0; i < 32; i++ {
		if probe(strconv.Itoa(i)) {
			return true
		}
	}
	return false
}
func (c *eqClient) get(prop string) string {
	return c.send(fmt.Sprintf("get_property:output:equalizer:%d:%s", c.instance, prop))
}

// EasyEffects 8.3 answers set_property with nothing, so only an explicit error fails here; callers read the value back.
func (c *eqClient) set(prop, value string) bool {
	reply, err := c.exchange(fmt.Sprintf("set_property:output:equalizer:%d:%s:%s", c.instance, prop, value))
	return err == nil && !strings.HasPrefix(reply, "error_")
}

func eqUnavailable(server, plugin, supported bool, code string) eqState {
	return eqState{ServerAvailable: server, PluginAvailable: plugin, Supported: supported, Bands: []eqBand{}, Error: code}
}

func (c *eqClient) state() eqState {
	if !c.lspAvailable {
		return eqUnavailable(true, false, true, "lsp_plugins_missing")
	}
	if !c.find() {
		return eqUnavailable(true, false, true, "plugin_not_found")
	}
	count, ok := eqInteger(c.get("numBands"))
	if !ok {
		return eqUnavailable(true, false, false, "server_api_unsupported")
	}
	id, bypass := c.instance, eqBool(c.get("bypass"))
	state := eqState{ServerAvailable: true, PluginAvailable: true, Supported: true, InstanceID: &id,
		NumBands: count, SplitChannels: eqBool(c.get("splitChannels")), Bypassed: &bypass, Bands: []eqBand{}}
	for i := 0; i < count && i < len(eqFrequencies); i++ {
		freq, gain := c.get(fmt.Sprintf("left:band%dFrequency", i)), c.get(fmt.Sprintf("left:band%dGain", i))
		if eqError(freq) || eqError(gain) {
			return eqUnavailable(true, true, false, "band_api_unsupported")
		}
		f, valid := eqNumber(freq)
		if !valid {
			f = float64(eqFrequencies[i])
		}
		g, valid := eqNumber(gain)
		if !valid {
			g = 0
		}
		state.Bands = append(state.Bands, eqBand{Index: i, Frequency: f, Gain: g})
	}
	return state
}

func (c *eqClient) writeNeutralPreset() error {
	side := map[string]any{}
	for i, f := range eqFrequencies {
		side[fmt.Sprintf("band%d", i)] = map[string]any{
			"frequency": f, "gain": 0, "mode": "RLC (BT)", "mute": false, "q": 4.36,
			"slope": "x1", "solo": false, "type": "Bell", "width": 4,
		}
	}
	preset := map[string]any{"output": map[string]any{
		"blocklist": []string{}, "plugins_order": []string{"equalizer#0"},
		"equalizer#0": map[string]any{
			"balance": 0, "bypass": false, "input-gain": 0, "left": side, "mode": "IIR",
			"num-bands": 10, "output-gain": 0, "pitch-left": 0, "pitch-right": 0,
			"right": side, "split-channels": false,
		},
	}}
	data, err := json.MarshalIndent(preset, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(c.presetDir, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(c.presetDir, ".inir-equalizer-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(append(data, '\n')); err != nil {
		_ = f.Close()
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), filepath.Join(c.presetDir, "iNiR Equalizer.json"))
}

func (c *eqClient) bootstrap() {
	if c.find() || !c.lspAvailable {
		return
	}
	// Only a confirmed empty output pipeline may be replaced.
	plugins, err := eqPlugins(c.configs[0])
	if err != nil || strings.Join(strings.Fields(plugins), "") != "" {
		return
	}
	if c.writeNeutralPreset() != nil {
		return
	}
	if eqError(c.send("load_preset:output:iNiR Equalizer")) {
		return
	}
	for i := 0; i < 20; i++ {
		if c.find() {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
}
func (c *eqClient) activate() bool {
	if !c.find() || !c.set("bypass", "false") {
		return false
	}
	v := c.get("bypass")
	return v == "false" || v == "0"
}
func (c *eqClient) tenBands() bool {
	return c.lspAvailable && c.find() && c.get("numBands") == "10"
}
func (c *eqClient) setPair(index int, property, value string, tolerance float64) bool {
	expected, ok := eqNumber(value)
	if !ok || index < 0 || index >= len(eqFrequencies) {
		return false
	}
	prop := fmt.Sprintf("band%d%s", index, property)
	if !c.set("left:"+prop, value) || !c.set("right:"+prop, value) {
		return false
	}
	actual, ok := eqNumber(c.get("left:" + prop))
	return ok && math.Abs(actual-expected) <= tolerance
}
func (c *eqClient) setBand(index int, gain string) bool {
	return c.activate() && c.setPair(index, "Gain", gain, 0.051)
}
func (c *eqClient) configure() {
	if !c.lspAvailable || !c.activate() || !c.set("numBands", "10") || !c.set("splitChannels", "0") {
		return
	}
	for i, f := range eqFrequencies {
		if !c.setPair(i, "Frequency", strconv.Itoa(f), 0.51) || !c.setBand(i, "0") {
			return
		}
	}
}

func runEasyEffects(args []string) int {
	c := newEQClient()
	info, err := os.Stat(c.socket)
	if err != nil || info.Mode()&os.ModeSocket == 0 {
		_ = json.NewEncoder(os.Stdout).Encode(eqUnavailable(false, false, true, "server_unavailable"))
		return 0
	}
	action := "get"
	if len(args) > 0 {
		action = args[0]
	}
	switch action {
	case "get":
	case "bootstrap":
		c.bootstrap()
	case "set-band":
		if len(args) == 3 {
			i, valid := eqInteger(args[1])
			_, gainValid := eqNumber(args[2])
			if valid && gainValid && i < len(eqFrequencies) && c.tenBands() {
				c.setBand(i, args[2])
			}
		}
	case "configure":
		c.configure()
	case "preset":
		if len(args) == 2 {
			if gains, ok := eqPresets[args[1]]; ok && c.tenBands() {
				for i, gain := range gains {
					if !c.setBand(i, strconv.Itoa(gain)) {
						break
					}
				}
			}
		}
	default:
		fmt.Fprintln(os.Stderr, "Usage: inir __easyeffects-eq <get|bootstrap|set-band INDEX GAIN|configure|preset NAME>")
		return 2
	}
	_ = json.NewEncoder(os.Stdout).Encode(c.state())
	return 0
}
