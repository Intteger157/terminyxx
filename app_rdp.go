package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"runtime"
	"strconv"

	"github.com/gorilla/websocket"

	"terminyxx/internal/rdpdrive"
	"terminyxx/internal/rdpgw"
)

func rdpGatewayOrigins(ctx context.Context) []string {
	origins := []string{"http://wails.localhost", "wails://wails"}
	if runtime.GOOS == "darwin" {
		// WKWebView can serialize a custom-scheme origin as opaque. An
		// issued ticket is required before either gateway endpoint upgrades.
		origins = append(origins, "null")
	}
	if dev, _ := ctx.Value("devserver").(string); dev != "" {
		if host, port, err := net.SplitHostPort(dev); err == nil {
			origins = append(origins, "http://"+net.JoinHostPort("wails.localhost", port), "wails://wails:"+port)
			for _, name := range []string{"localhost", "127.0.0.1", "::1"} {
				origins = append(origins, "http://"+net.JoinHostPort(name, port))
			}
			if host != "" {
				origins = append(origins, "http://"+dev)
			}
		}
	}
	return origins
}

// RDPSession is what the built-in RDP client (IronRDP in the webview) needs
// to start a session through the local gateway.
type RDPSession struct {
	ProxyURL    string `json:"proxyUrl"`
	Token       string `json:"token"`
	Destination string `json:"destination"`
	Username    string `json:"username"`
	Password    string `json:"password"`
	Domain      string `json:"domain"`
	Width       int    `json:"width"`
	Height      int    `json:"height"`
	Clipboard   bool   `json:"clipboard"`
	// Printers redirects the local printers, plus a virtual printer whose
	// documents open here as PDFs.
	Printers bool `json:"printers"`
	// PrinterDrivers is "universal" or "native" (see rdp.Options).
	PrinterDrivers string `json:"printerDrivers"`
	// Audio is the profile's audio mode: "local" plays remote sound here,
	// "remote" leaves it on the server, "off" mutes it.
	Audio string `json:"audio"`
	// Drives are the shared folders to announce on the drive channel.
	Drives []rdpdrive.Drive `json:"drives"`
	// DrivesFailed lists shared folders that could not be opened.
	DrivesFailed []string `json:"drivesFailed"`
	// DriveURL opens the WebSocket that serves the drives (see rdpdrive.Serve).
	DriveURL string `json:"driveUrl"`
	// DriveTrace asks the client to trace every drive request it sees
	// (TERMINYXX_RDP_TRACE=1; the lines go to rdp-drives.log).
	DriveTrace bool `json:"driveTrace"`
}

// RDPOpen prepares a built-in RDP session for one connection attempt. It fetches the server
// certificate first: an untrusted one comes back as an
// RDPCERT_UNKNOWN|… / RDPCERT_CHANGED|… error, and the retry passes its
// fingerprint as acceptFingerprint to trust it. password overrides the saved
// one (empty = use the keychain). The returned password exists only because
// CredSSP runs in the webview.
func (a *App) RDPOpen(tabID, profileID, password, acceptFingerprint string) (RDPSession, error) {
	if err := a.guard(); err != nil {
		return RDPSession{}, err
	}
	if a.data == nil || a.rdpgw == nil {
		return RDPSession{}, errors.New("storage is unavailable")
	}
	if tabID == "" {
		return RDPSession{}, errors.New("RDP connection ID is required")
	}
	attempt := a.rdpgw.Begin(a.ctx, tabID)
	prepared := false
	defer func() {
		if !prepared {
			attempt.Close()
		}
	}()
	p, err := a.data.GetRDPProfile(profileID)
	if err != nil {
		return RDPSession{}, err
	}
	port := p.Port
	if port == 0 {
		port = 3389
	}
	ctx := attempt.Context()
	chain, err := rdpgw.Probe(ctx, p.Host, port)
	if err != nil {
		return RDPSession{}, localNetworkHint(fmt.Errorf("could not reach %s: %w", p.Host, err))
	}
	if err := ctx.Err(); err != nil {
		return RDPSession{}, err
	}
	dest := net.JoinHostPort(p.Host, strconv.Itoa(port))
	if err := a.rdpgw.Trust().Check(dest, p.Host, chain); err != nil {
		var ue *rdpgw.UntrustedError
		if !errors.As(err, &ue) || acceptFingerprint == "" || acceptFingerprint != ue.Fingerprint {
			return RDPSession{}, err
		}
		if err := a.rdpgw.Trust().Trust(dest, ue.Fingerprint, ue.Cert); err != nil {
			return RDPSession{}, fmt.Errorf("save certificate: %w", err)
		}
	}
	url, token, err := attempt.Issue(p.Host, port)
	if err != nil {
		return RDPSession{}, err
	}
	if password == "" {
		password = p.Password
	}
	driveSession, drivesFailed := openDrives(p.Options.DrivePaths, p.Options.AllDrives, p.Options.DrivesReadOnly)
	drives := driveSession.Drives()
	driveURL := ""
	if len(drives) > 0 {
		driveURL, err = attempt.IssueChannel(func(ctx context.Context, ws *websocket.Conn) {
			a.serveDrives(ctx, tabID, driveSession, ws, attempt.TraceID())
		}, driveSession.Close)
		if err != nil {
			driveSession.Close()
			return RDPSession{}, err
		}
	} else {
		driveSession.Close()
	}
	if err := ctx.Err(); err != nil {
		return RDPSession{}, err
	}
	prepared = true
	return RDPSession{
		ProxyURL:       url,
		Token:          token,
		Destination:    dest,
		Username:       p.Username,
		Password:       password,
		Domain:         p.Domain,
		Width:          p.Width,
		Height:         p.Height,
		Clipboard:      p.Options.Clipboard,
		Printers:       p.Options.Printers,
		PrinterDrivers: p.Options.PrinterDrivers,
		Audio:          p.Options.Audio,
		Drives:         drives,
		DrivesFailed:   drivesFailed,
		DriveURL:       driveURL,
		DriveTrace:     driveURL != "" && os.Getenv("TERMINYXX_RDP_TRACE") == "1",
	}, nil
}

// RDPClose ends the built-in RDP session of tabID.
func (a *App) RDPClose(tabID string) {
	if tabID == "" {
		return
	}
	if a.rdpgw != nil {
		a.rdpgw.Close(tabID)
	}
}

// RDPLastError explains why the last session of tabID failed on the gateway
// side (the client itself only gets an error code).
func (a *App) RDPLastError(tabID string) string {
	if a.rdpgw == nil {
		return ""
	}
	return a.rdpgw.LastError(tabID)
}
