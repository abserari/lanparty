package netstack

import (
	"context"
	"encoding/binary"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestUPnPLocationSSRFGuard(t *testing.T) {
	cases := []struct {
		url           string
		allowLoopback bool
		want          bool
	}{
		{"http://192.168.1.1:5000/rootDesc.xml", false, true},
		{"http://10.0.0.1:49152/igd.xml", false, true},
		{"http://172.16.0.1:1900/desc.xml", false, true},
		{"http://169.254.169.254/latest/meta-data/", false, false},
		{"http://127.0.0.1:5000/desc.xml", false, false},
		{"http://127.0.0.1:5000/desc.xml", true, true},
		{"http://8.8.8.8:80/evil.xml", false, false},
		{"https://192.168.1.1/desc.xml", false, false},
		{"http://router.local/desc.xml", false, false},
	}
	for _, tc := range cases {
		if got := isAllowedUPnPLocation(tc.url, tc.allowLoopback); got != tc.want {
			t.Errorf("isAllowedUPnPLocation(%q, %v) = %v, want %v", tc.url, tc.allowLoopback, got, tc.want)
		}
	}
}

func TestParseSSDPResponse(t *testing.T) {
	igdResp := "HTTP/1.1 200 OK\r\n" +
		"LOCATION: http://192.168.1.1:5000/rootDesc.xml\r\n" +
		"ST: urn:schemas-upnp-org:device:InternetGatewayDevice:2\r\n\r\n"
	loc, isIGD := parseSSDPResponse(igdResp)
	if loc != "http://192.168.1.1:5000/rootDesc.xml" || !isIGD {
		t.Fatalf("got (%q, %v), want IGD=true", loc, isIGD)
	}

	tvResp := "HTTP/1.1 200 OK\r\n" +
		"LOCATION: http://192.168.1.25:8080/tv.xml\r\n" +
		"ST: urn:schemas-upnp-org:device:MediaRenderer:1\r\n\r\n"
	loc2, isIGD2 := parseSSDPResponse(tvResp)
	if loc2 != "http://192.168.1.25:8080/tv.xml" || isIGD2 {
		t.Fatalf("got (%q, %v), want IGD=false", loc2, isIGD2)
	}
}

func TestUPnPIGDPortMappingRoundTripAnd725Fallback(t *testing.T) {
	var addCalls atomic.Int32
	var deleteCalls atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/rootDesc.xml":
			w.Header().Set("Content-Type", "text/xml")
			_, _ = w.Write([]byte(`<?xml version="1.0"?>
<root xmlns="urn:schemas-upnp-org:device-1-0">
  <device>
    <deviceList>
      <device>
        <serviceList>
          <service>
            <serviceType>urn:schemas-upnp-org:service:WANIPConnection:1</serviceType>
            <controlURL>/ctl/IPConn</controlURL>
          </service>
        </serviceList>
      </device>
    </deviceList>
  </device>
</root>`))
		case "/ctl/IPConn":
			body, _ := io.ReadAll(r.Body)
			action := r.Header.Get("SOAPAction")
			switch {
			case strings.Contains(action, "#GetExternalIPAddress"):
				_, _ = w.Write([]byte(`<s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/"><s:Body><u:GetExternalIPAddressResponse xmlns:u="urn:schemas-upnp-org:service:WANIPConnection:1"><NewExternalIPAddress>203.0.113.42</NewExternalIPAddress></u:GetExternalIPAddressResponse></s:Body></s:Envelope>`))
			case strings.Contains(action, "#AddPortMapping"):
				n := addCalls.Add(1)
				// Simulate router requiring permanent lease (error 725) on first attempt.
				if n == 1 && strings.Contains(string(body), "<NewLeaseDuration>3600</NewLeaseDuration>") {
					w.WriteHeader(http.StatusInternalServerError)
					_, _ = w.Write([]byte(`<errorCode>725</errorCode><errorDescription>OnlyPermanentLeasesSupported</errorDescription>`))
					return
				}
				if !strings.Contains(string(body), "<NewExternalPort>51820</NewExternalPort>") {
					t.Errorf("unexpected AddPortMapping body: %s", string(body))
				}
				_, _ = w.Write([]byte(`<s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/"><s:Body><u:AddPortMappingResponse xmlns:u="urn:schemas-upnp-org:service:WANIPConnection:1"/></s:Body></s:Envelope>`))
			case strings.Contains(action, "#DeletePortMapping"):
				deleteCalls.Add(1)
				_, _ = w.Write([]byte(`<s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/"><s:Body><u:DeletePortMappingResponse xmlns:u="urn:schemas-upnp-org:service:WANIPConnection:1"/></s:Body></s:Envelope>`))
			default:
				w.WriteHeader(http.StatusBadRequest)
			}
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	m, err := mapUDPPortUPnPAtLocation(ctx, srv.URL+"/rootDesc.xml", net.IPv4(192, 168, 1, 50), 51820, 3600, PhysicalUplink{}, true)
	if err != nil {
		t.Fatalf("mapUDPPortUPnPAtLocation failed: %v", err)
	}
	if m.Protocol != "UPnP-IGD" || m.ExternalAddr() != "203.0.113.42:51820" || m.LeaseSeconds != 0 {
		t.Fatalf("unexpected UPnP mapping: %+v", m)
	}
	if addCalls.Load() != 2 {
		t.Fatalf("expected 2 AddPortMapping attempts (725 fallback), got %d", addCalls.Load())
	}

	if err := m.Renew(ctx); err != nil {
		t.Fatalf("Renew failed: %v", err)
	}
	if err := m.Release(ctx); err != nil {
		t.Fatalf("Release failed: %v", err)
	}
	// Release must be idempotent.
	if err := m.Release(ctx); err != nil {
		t.Fatalf("second Release failed: %v", err)
	}
	if deleteCalls.Load() != 1 {
		t.Fatalf("expected 1 DeletePortMapping call, got %d", deleteCalls.Load())
	}
}

func TestUPnPRejectsCGNATAndCrossHostControlURL(t *testing.T) {
	var addCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/cgnat.xml":
			_, _ = w.Write([]byte(`<root><device><serviceList><service><serviceType>urn:schemas-upnp-org:service:WANIPConnection:1</serviceType><controlURL>/ctl</controlURL></service></serviceList></device></root>`))
		case "/crosshost.xml":
			_, _ = w.Write([]byte(`<root><device><serviceList><service><serviceType>urn:schemas-upnp-org:service:WANIPConnection:1</serviceType><controlURL>http://192.168.1.254:80/ctl</controlURL></service></serviceList></device></root>`))
		case "/ctl":
			action := r.Header.Get("SOAPAction")
			if strings.Contains(action, "#GetExternalIPAddress") {
				_, _ = w.Write([]byte(`<s:Envelope><s:Body><u:GetExternalIPAddressResponse><NewExternalIPAddress>100.64.5.6</NewExternalIPAddress></u:GetExternalIPAddressResponse></s:Body></s:Envelope>`))
				return
			}
			addCalls.Add(1)
			w.WriteHeader(http.StatusOK)
		}
	}))
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	if _, err := mapUDPPortUPnPAtLocation(ctx, srv.URL+"/cgnat.xml", net.IPv4(192, 168, 1, 50), 51820, 3600, PhysicalUplink{}, true); err == nil {
		t.Fatal("expected CGNAT external IP to be rejected before AddPortMapping")
	}
	if addCalls.Load() != 0 {
		t.Fatalf("AddPortMapping should not be called on CGNAT WAN, got %d calls", addCalls.Load())
	}
	if _, err := mapUDPPortUPnPAtLocation(ctx, srv.URL+"/crosshost.xml", net.IPv4(192, 168, 1, 50), 51820, 3600, PhysicalUplink{}, true); err == nil {
		t.Fatal("expected cross-host controlURL to be rejected")
	}
}

func TestNATPMPRoundTrip(t *testing.T) {
	srvConn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		t.Fatal(err)
	}
	defer srvConn.Close()
	gwAddr := srvConn.LocalAddr().(*net.UDPAddr)

	var unmapped atomic.Bool
	go func() {
		buf := make([]byte, 64)
		for {
			n, src, err := srvConn.ReadFromUDP(buf)
			if err != nil {
				return
			}
			if n >= 2 && buf[0] == 0x00 && buf[1] == 0x00 {
				var resp [12]byte
				resp[0] = 0x00
				resp[1] = 0x80
				copy(resp[8:12], net.IPv4(198, 51, 100, 77).To4())
				_, _ = srvConn.WriteToUDP(resp[:], src)
			} else if n >= 12 && buf[0] == 0x00 && buf[1] == 0x01 {
				intPort := binary.BigEndian.Uint16(buf[4:6])
				extPort := binary.BigEndian.Uint16(buf[6:8])
				lease := binary.BigEndian.Uint32(buf[8:12])
				if lease == 0 {
					unmapped.Store(true)
				}
				var resp [16]byte
				resp[0] = 0x00
				resp[1] = 0x81
				// Special sentinel port 44444 simulates a mismatched internal port response.
				if intPort == 44444 {
					binary.BigEndian.PutUint16(resp[8:10], 55555)
				} else {
					binary.BigEndian.PutUint16(resp[8:10], intPort)
				}
				binary.BigEndian.PutUint16(resp[10:12], extPort)
				binary.BigEndian.PutUint32(resp[12:16], lease)
				_, _ = srvConn.WriteToUDP(resp[:], src)
			}
		}
	}()

	clientConn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		t.Fatal(err)
	}
	defer clientConn.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	extIP, err := natPMPExternalAddress(ctx, clientConn, gwAddr)
	if err != nil {
		t.Fatalf("natPMPExternalAddress failed: %v", err)
	}
	if !extIP.Equal(net.IPv4(198, 51, 100, 77)) {
		t.Fatalf("extIP = %v, want 198.51.100.77", extIP)
	}

	extPort, lease, err := natPMPMapUDP(ctx, clientConn, gwAddr, 43210, 43210, 3600)
	if err != nil {
		t.Fatalf("natPMPMapUDP failed: %v", err)
	}
	if extPort != 43210 || lease != 3600 {
		t.Fatalf("got extPort=%d lease=%d, want 43210/3600", extPort, lease)
	}

	if _, _, err := natPMPMapUDP(ctx, clientConn, gwAddr, 44444, 44444, 3600); err == nil {
		t.Fatal("expected NAT-PMP internal port mismatch to fail")
	}

	if _, _, err := natPMPMapUDP(ctx, clientConn, gwAddr, 43210, 0, 0); err != nil {
		t.Fatalf("natPMP unmap failed: %v", err)
	}
	if !unmapped.Load() {
		t.Fatal("expected server to observe NAT-PMP unmap (lease=0)")
	}
}
