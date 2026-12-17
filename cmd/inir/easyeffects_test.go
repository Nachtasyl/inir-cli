package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
)

type eqFixture struct {
	mu        sync.Mutex
	silentSet bool
	installed bool
	loads     int
	props     map[string]string
}

func newEQFixture(t *testing.T, installed bool) (*eqClient, *eqFixture) {
	t.Helper()
	dir, err := os.MkdirTemp("", "inir-eq-test-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	socket := filepath.Join(dir, "socket")
	ln, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	t.Cleanup(func() { ln.Close(); <-done })
	f := &eqFixture{installed: installed, props: map[string]string{"numBands": "10", "splitChannels": "true", "bypass": "true"}}
	for i, freq := range eqFrequencies {
		for _, side := range []string{"left", "right"} {
			f.props[fmt.Sprintf("%s:band%dFrequency", side, i)] = strconv.Itoa(freq)
			f.props[fmt.Sprintf("%s:band%dGain", side, i)] = "0"
		}
	}
	go func() {
		defer close(done)
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			line, _ := bufio.NewReader(conn).ReadString('\n')
			f.mu.Lock()
			response := f.handle(strings.TrimSpace(line))
			f.mu.Unlock()
			if response != "" {
				fmt.Fprintf(conn, "status\r\n%s\r\n", response)
			}
			conn.Close()
		}
	}()
	c := &eqClient{socket: socket, configs: []string{filepath.Join(dir, "easyeffectsrc")}, presetDir: filepath.Join(dir, "output"), lspAvailable: true, instance: -1}
	return c, f
}

func (f *eqFixture) handle(command string) string {
	if command == "load_preset:output:iNiR Equalizer" {
		f.loads++
		f.installed = true
		return "ok"
	}
	fields := strings.Split(command, ":")
	if len(fields) < 5 || !f.installed || fields[1] != "output" || fields[2] != "equalizer" || fields[3] != "7" {
		return "error_plugin_not_found"
	}
	prop := fields[4:]
	switch fields[0] {
	case "get_property":
		if v, ok := f.props[strings.Join(prop, ":")]; ok {
			return v
		}
	case "set_property":
		if len(prop) < 2 {
			break
		}
		key := strings.Join(prop[:len(prop)-1], ":")
		f.props[key] = prop[len(prop)-1]
		if f.silentSet {
			return ""
		}
		return "ok"
	}
	return "error_property"
}

func TestEasyEffectsRejectedWrite(t *testing.T) {
	c, _ := newEQFixture(t, false)
	if c.set("bypass", "false") {
		t.Fatal("accepted explicit server error")
	}
	c.socket += ".missing"
	if c.set("bypass", "false") {
		t.Fatal("accepted transport failure")
	}
}

// EasyEffects 8.3 sends no reply to set_property.
func TestEasyEffectsSilentSetProperty(t *testing.T) {
	c, f := newEQFixture(t, true)
	if err := os.WriteFile(c.configs[0], []byte("[StreamOutputs]\nplugins=equalizer#7\n"), 0600); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	f.silentSet = true
	f.mu.Unlock()
	if !c.setBand(3, "4.5") {
		t.Fatal("set band with silent set_property")
	}
	f.mu.Lock()
	left, right := f.props["left:band3Gain"], f.props["right:band3Gain"]
	f.mu.Unlock()
	if left != "4.5" || right != "4.5" {
		t.Fatalf("gains: %s %s", left, right)
	}
	c.configure()
	if s := c.state(); s.NumBands != 10 || s.Bands[3].Gain != 0 || s.Bands[9].Frequency != float64(eqFrequencies[9]) {
		t.Fatalf("configured: %+v", s)
	}
}

func TestEasyEffectsSocketContract(t *testing.T) {
	c, f := newEQFixture(t, true)
	if err := os.WriteFile(c.configs[0], []byte("[StreamOutputs]\nplugins=compressor#0, equalizer#7\n"), 0600); err != nil {
		t.Fatal(err)
	}
	c.forced = "99"
	s := c.state()
	if !s.ServerAvailable || !s.PluginAvailable || !s.Supported || s.InstanceID == nil || *s.InstanceID != 7 || len(s.Bands) != 10 || s.Bypassed == nil || !*s.Bypassed {
		t.Fatalf("state: %+v", s)
	}
	if !c.tenBands() || !c.setBand(3, "-2.5") {
		t.Fatal("set band")
	}
	s = c.state()
	if s.Bands[3].Gain != -2.5 || *s.Bypassed {
		t.Fatalf("set readback: %+v", s)
	}
	f.mu.Lock()
	right := f.props["right:band3Gain"]
	f.mu.Unlock()
	if right != "-2.5" {
		t.Fatalf("right gain: %s", right)
	}
	for i, g := range eqPresets["Rock"] {
		if !c.setBand(i, strconv.Itoa(g)) {
			t.Fatalf("preset band %d", i)
		}
	}
	s = c.state()
	for i, g := range eqPresets["Rock"] {
		if s.Bands[i].Gain != float64(g) {
			t.Fatalf("preset gain %d", i)
		}
	}
	c.configure()
	s = c.state()
	if s.SplitChannels || *s.Bypassed || s.NumBands != 10 {
		t.Fatalf("configured: %+v", s)
	}
	for i, b := range s.Bands {
		if b.Gain != 0 || b.Frequency != float64(eqFrequencies[i]) {
			t.Fatalf("configured band: %+v", b)
		}
	}
	if c.setPair(10, "Gain", "0", 0.05) || c.setPair(0, "Gain", "NaN", 0.05) || c.setPair(0, "Gain", "0\nset_property", 0.05) {
		t.Fatal("accepted invalid input")
	}
	f.mu.Lock()
	delete(f.props, "left:band0Gain")
	f.mu.Unlock()
	if s := c.state(); s.Supported || s.Error != "band_api_unsupported" {
		t.Fatalf("unsupported: %+v", s)
	}
	c.lspAvailable = false
	if s := c.state(); s.Error != "lsp_plugins_missing" {
		t.Fatalf("lsp: %+v", s)
	}
}

func TestEasyEffectsBootstrapPreservesUserPipeline(t *testing.T) {
	c, f := newEQFixture(t, false)
	c.bootstrap()
	if err := os.WriteFile(c.configs[0], []byte("[StreamOutputs]\nplugins=compressor#2\n"), 0600); err != nil {
		t.Fatal(err)
	}
	c.bootstrap()
	f.mu.Lock()
	loads := f.loads
	f.mu.Unlock()
	if loads != 0 {
		t.Fatal("replaced unconfirmed/nonempty pipeline")
	}
	if _, err := os.Stat(c.presetDir); !os.IsNotExist(err) {
		t.Fatal("wrote preset for nonempty chain")
	}
	if err := os.WriteFile(c.configs[0], []byte("[StreamOutputs]\nplugins=\n"), 0600); err != nil {
		t.Fatal(err)
	}
	c.bootstrap()
	s := c.state()
	if s.InstanceID == nil || *s.InstanceID != 7 || len(s.Bands) != 10 {
		t.Fatalf("bootstrap: %+v", s)
	}
	f.mu.Lock()
	loads = f.loads
	f.mu.Unlock()
	if loads != 1 {
		t.Fatalf("loads: %d", loads)
	}
	path := filepath.Join(c.presetDir, "iNiR Equalizer.json")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var preset struct {
		Output map[string]json.RawMessage `json:"output"`
	}
	if err := json.Unmarshal(data, &preset); err != nil {
		t.Fatal(err)
	}
	if string(preset.Output["plugins_order"]) == "" || preset.Output["equalizer#0"] == nil {
		t.Fatal("missing neutral equalizer")
	}
	var plugin struct {
		Bands       int `json:"num-bands"`
		Left, Right map[string]struct{ Frequency, Gain float64 }
	}
	if err := json.Unmarshal(preset.Output["equalizer#0"], &plugin); err != nil {
		t.Fatal(err)
	}
	if plugin.Bands != 10 || len(plugin.Left) != 10 || len(plugin.Right) != 10 {
		t.Fatal("invalid preset band count")
	}
	for i, f := range eqFrequencies {
		key := fmt.Sprintf("band%d", i)
		if plugin.Left[key].Frequency != float64(f) || plugin.Right[key] != plugin.Left[key] || plugin.Left[key].Gain != 0 {
			t.Fatalf("neutral band %d", i)
		}
	}
}
