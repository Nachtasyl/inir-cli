// This code was written by: Hikari.
package main

import (
	"bufio"
	"context"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"
)

func latencySample(ctx context.Context, address string) int64 {
	start := time.Now()
	dialer := net.Dialer{Timeout: 2 * time.Second}
	conn, err := dialer.DialContext(ctx, "tcp", address)
	if conn != nil {
		_ = conn.Close()
	}
	if err == nil || errors.Is(err, syscall.ECONNREFUSED) {
		return time.Since(start).Microseconds()
	}
	return -1
}

func runLatencyMonitor(args []string) int {
	if len(args) == 1 && args[0] == "--probe" {
		fmt.Println("inir-latency-v1")
		return 0
	}
	if len(args) != 2 || net.ParseIP(args[0]) == nil {
		return 2
	}
	port, err := strconv.Atoi(args[1])
	if err != nil || port < 1 || port > 65535 {
		return 2
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer cancel()
	address := net.JoinHostPort(args[0], args[1])
	for ctx.Err() == nil {
		sample := latencySample(ctx, address)
		if ctx.Err() != nil {
			break
		}
		if _, err := fmt.Println(sample); err != nil {
			return 1
		}
		select {
		case <-ctx.Done():
			return 0
		case <-time.After(time.Second):
		}
	}
	return 0
}

func defaultIPv4Route(input io.Reader) (string, string) {
	scanner := bufio.NewScanner(input)
	var name, gateway string
	var best uint64
	for scanner.Scan() {
		f := strings.Fields(scanner.Text())
		if len(f) < 8 || f[1] != "00000000" || f[7] != "00000000" {
			continue
		}
		flags, err := strconv.ParseUint(f[3], 16, 64)
		if err != nil || flags&1 == 0 {
			continue
		}
		metric, err := strconv.ParseUint(f[6], 10, 64)
		if err != nil || (name != "" && metric >= best) {
			continue
		}
		bytes, err := hex.DecodeString(f[2])
		if err != nil || len(bytes) != 4 {
			continue
		}
		name, best = f[0], metric
		var addr [4]byte
		binary.BigEndian.PutUint32(addr[:], binary.LittleEndian.Uint32(bytes))
		gateway = net.IP(addr[:]).String()
		if gateway == "0.0.0.0" {
			gateway = ""
		}
	}
	return name, gateway
}

func runNetworkDetails(args []string) int {
	if len(args) == 1 && args[0] == "--probe" {
		fmt.Println("inir-network-details-v1")
		return 0
	}
	if len(args) != 0 {
		return 2
	}
	var name, gateway, local, mac string
	if f, err := os.Open("/proc/net/route"); err == nil {
		name, gateway = defaultIPv4Route(f)
		f.Close()
	}
	if iface, err := net.InterfaceByName(name); err == nil {
		mac = iface.HardwareAddr.String()
		if addrs, err := iface.Addrs(); err == nil {
			for _, addr := range addrs {
				if ip, _, err := net.ParseCIDR(addr.String()); err == nil && ip.To4() != nil {
					local = ip.String()
					break
				}
			}
		}
	}
	fmt.Printf("interface=%s\nlocal=%s\ngateway=%s\nmac=%s\n", name, local, gateway, mac)
	return 0
}
