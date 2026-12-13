// This code was written by: Hikari.
package main

import (
	"context"
	"net"
	"strings"
	"testing"
)

func TestDefaultIPv4Route(t *testing.T) {
	input := "Iface Destination Gateway Flags RefCnt Use Metric Mask\n" +
		"eth0 00000000 0101A8C0 0003 0 0 100 00000000\n" +
		"wlan0 00000000 0100000A 0003 0 0 20 00000000\n" +
		"down 00000000 0100000B 0000 0 0 0 00000000\n" +
		"local 00000000 0100000C 0003 0 0 0 FFFFFFFF\n"
	iface, gateway := defaultIPv4Route(strings.NewReader(input))
	if iface != "wlan0" || gateway != "10.0.0.1" {
		t.Fatalf("%s %s", iface, gateway)
	}
	iface, gateway = defaultIPv4Route(strings.NewReader(""))
	if iface != "" || gateway != "" {
		t.Fatalf("unexpected route %s %s", iface, gateway)
	}
	iface, gateway = defaultIPv4Route(strings.NewReader("wg0 00000000 00000000 0001 0 0 0 00000000"))
	if iface != "wg0" || gateway != "" {
		t.Fatalf("unexpected point-to-point route %s %s", iface, gateway)
	}
}

func TestLatencySample(t *testing.T) {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := listener.Addr().String()
	if sample := latencySample(context.Background(), address); sample < 0 {
		t.Fatal("open listener counted as lost")
	}
	listener.Close()
	if sample := latencySample(context.Background(), address); sample < 0 {
		t.Fatal("TCP refusal counted as lost")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if sample := latencySample(ctx, address); sample >= 0 {
		t.Fatal("canceled probe counted as a reply")
	}
}
