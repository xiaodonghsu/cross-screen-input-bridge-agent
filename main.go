package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/gorilla/websocket"
	qrcode "github.com/skip2/go-qrcode"
)

type config struct {
	host          string
	port          string
	discoveryPort string
	path          string
	debug         bool
}

type clientMessage struct {
	Type    string          `json:"type"`
	Content json.RawMessage `json:"content"`
}

type discoveryPayload struct {
	IP         string `json:"ip"`
	WSPort     int    `json:"wsPort"`
	Path       string `json:"path"`
	DeviceName string `json:"deviceName"`
}

type networkAddress struct {
	IP        string
	Interface string
}

var nextConnID uint64

var upgrader = websocket.Upgrader{
	CheckOrigin: func(r *http.Request) bool {
		return true
	},
}

func main() {
	cfg := parseConfig()
	log.SetFlags(log.LstdFlags | log.Lmicroseconds | log.Lshortfile)

	endpoint := endpointPath(cfg.path)
	mux := http.NewServeMux()
	mux.HandleFunc(endpoint, inputHandler(cfg))
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		log.Printf("http request method=%s path=%s remote=%s user_agent=%q", r.Method, r.URL.Path, r.RemoteAddr, r.UserAgent())
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		_, _ = fmt.Fprintf(w, "InputBridge PC agent is running. Connect WebSocket to %s\n", endpoint)
	})

	server := &http.Server{
		Addr:              net.JoinHostPort(cfg.host, cfg.port),
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
	}

	listener, err := net.Listen("tcp", server.Addr)
	if err != nil {
		log.Fatalf("listen failed: %v", err)
	}

	addr := listener.Addr().(*net.TCPAddr)
	linkHost := cfg.host
	if linkHost == "" || linkHost == "0.0.0.0" || linkHost == "::" {
		linkHost = chooseLANIPv4()
	}
	wsPort := addr.Port
	wsURL := fmt.Sprintf("ws://%s%s", net.JoinHostPort(linkHost, fmt.Sprint(wsPort)), endpoint)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	fmt.Println("InputBridge PC agent started")
	fmt.Printf("WebSocket: %s\n\n", wsURL)
	printQRCode(wsURL)
	fmt.Printf("\nUDP discovery: udp://%s:%s\n", discoveryListenHost(cfg.host), cfg.discoveryPort)
	fmt.Println("Keep this window open. Press Ctrl+C to stop.")

	errCh := make(chan error, 1)
	go func() {
		errCh <- server.Serve(listener)
	}()
	discoveryConn, err := startUDPDiscovery(ctx, cfg, linkHost, wsPort)
	if err != nil {
		log.Printf("udp discovery disabled: %v", err)
	} else {
		defer discoveryConn.Close()
	}

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)

	select {
	case <-stop:
		cancel()
		shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer shutdownCancel()
		if err := server.Shutdown(shutdownCtx); err != nil {
			log.Printf("shutdown failed: %v", err)
		}
	case err := <-errCh:
		if !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("server failed: %v", err)
		}
	}
}

func parseConfig() config {
	var cfg config
	flag.StringVar(&cfg.host, "host", "0.0.0.0", "host/interface to listen on")
	flag.StringVar(&cfg.port, "port", "12345", "port to listen on, use 0 for a random free port")
	flag.StringVar(&cfg.discoveryPort, "discovery-port", "", "UDP discovery port to listen on, defaults to -port")
	flag.StringVar(&cfg.path, "path", "inputbridge", "websocket URL path without leading slash")
	flag.BoolVar(&cfg.debug, "debug", false, "print detailed websocket diagnostics")
	flag.Parse()

	if strings.TrimSpace(cfg.discoveryPort) == "" {
		cfg.discoveryPort = cfg.port
	}
	cfg.path = cleanURLPath(cfg.path)
	return cfg
}

func startUDPDiscovery(ctx context.Context, cfg config, linkHost string, wsPort int) (net.PacketConn, error) {
	deviceName, err := os.Hostname()
	if err != nil || strings.TrimSpace(deviceName) == "" {
		deviceName = "InputBridge-PC"
	}

	response, err := json.Marshal(discoveryPayload{
		IP:         linkHost,
		WSPort:     wsPort,
		Path:       cfg.path,
		DeviceName: deviceName,
	})
	if err != nil {
		return nil, err
	}

	addr := net.JoinHostPort(discoveryListenHost(cfg.host), cfg.discoveryPort)
	conn, err := net.ListenPacket("udp4", addr)
	if err != nil {
		return nil, err
	}

	log.Printf("udp discovery listening addr=%s response=%s", conn.LocalAddr(), string(response))
	go udpDiscoveryLoop(ctx, conn, response, cfg.debug)
	return conn, nil
}

func udpDiscoveryLoop(ctx context.Context, conn net.PacketConn, response []byte, debug bool) {
	buf := make([]byte, 2048)
	for {
		select {
		case <-ctx.Done():
			return
		default:
		}

		_ = conn.SetReadDeadline(time.Now().Add(500 * time.Millisecond))
		n, remote, err := conn.ReadFrom(buf)
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return
			}
			var netErr net.Error
			if errors.As(err, &netErr) && netErr.Timeout() {
				continue
			}
			log.Printf("udp discovery read failed: %v", err)
			continue
		}

		receivedAt := time.Now()
		if debug {
			log.Printf("udp discovery packet remote=%s bytes=%d preview=%q", remote, n, preview(buf[:n], 80))
		}

		written, err := conn.WriteTo(response, remote)
		elapsed := time.Since(receivedAt)
		if err != nil {
			log.Printf("udp discovery reply failed remote=%s elapsed=%s err=%v", remote, elapsed.Round(time.Millisecond), err)
			continue
		}
		if debug {
			log.Printf("udp discovery reply sent remote=%s bytes=%d elapsed=%s", remote, written, elapsed.Round(time.Millisecond))
		}
	}
}

func discoveryListenHost(host string) string {
	if host == "" || host == "::" {
		return "0.0.0.0"
	}
	if parsed := net.ParseIP(host); parsed != nil && parsed.To4() == nil {
		return "0.0.0.0"
	}
	return host
}

func cleanURLPath(path string) string {
	path = strings.TrimSpace(path)
	path = strings.Trim(path, "/")
	if path == "" {
		return "inputbridge"
	}
	return path
}

func endpointPath(path string) string {
	return "/" + cleanURLPath(path)
}

func inputHandler(cfg config) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		connID := atomic.AddUint64(&nextConnID, 1)
		start := time.Now()
		remote := r.RemoteAddr

		if cfg.debug {
			logHandshake(connID, r)
		}

		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			log.Printf("[conn:%d] websocket upgrade failed remote=%s err=%v", connID, remote, err)
			return
		}
		defer conn.Close()

		log.Printf("[conn:%d] client connected remote=%s local=%s", connID, remote, conn.LocalAddr())
		defer func() {
			log.Printf("[conn:%d] client disconnected remote=%s duration=%s", connID, remote, time.Since(start).Round(time.Millisecond))
		}()

		conn.SetCloseHandler(func(code int, text string) error {
			log.Printf("[conn:%d] close frame received code=%d text=%q", connID, code, text)
			message := websocket.FormatCloseMessage(code, "")
			_ = conn.WriteControl(websocket.CloseMessage, message, time.Now().Add(time.Second))
			return nil
		})
		conn.SetPongHandler(func(appData string) error {
			if cfg.debug {
				log.Printf("[conn:%d] pong received data=%q", connID, appData)
			}
			return nil
		})

		for {
			messageType, data, err := conn.ReadMessage()
			if err != nil {
				logReadError(connID, remote, err)
				return
			}

			if cfg.debug {
				log.Printf("[conn:%d] message received type=%s bytes=%d preview=%q", connID, messageTypeName(messageType), len(data), preview(data, 120))
			}

			if messageType != websocket.TextMessage && messageType != websocket.BinaryMessage {
				if cfg.debug {
					log.Printf("[conn:%d] message ignored unsupported_type=%s", connID, messageTypeName(messageType))
				}
				continue
			}

			if err := handleClientMessage(connID, data, cfg.debug); err != nil {
				log.Printf("[conn:%d] message handling failed: %v", connID, err)
				if writeErr := conn.WriteJSON(map[string]string{"status": "error", "message": err.Error()}); writeErr != nil {
					log.Printf("[conn:%d] ack write failed after handling error: %v", connID, writeErr)
					return
				}
				continue
			}

			if err := conn.WriteJSON(map[string]string{"status": "ok"}); err != nil {
				log.Printf("[conn:%d] ack write failed: %v", connID, err)
				return
			}
			if cfg.debug {
				log.Printf("[conn:%d] ack sent status=ok", connID)
			}
		}
	}
}

func handleClientMessage(connID uint64, data []byte, debug bool) error {
	var msg clientMessage
	if err := json.Unmarshal(data, &msg); err != nil {
		return fmt.Errorf("invalid json message: %w", err)
	}

	switch strings.ToLower(strings.TrimSpace(msg.Type)) {
	case "text":
		var text string
		if err := json.Unmarshal(msg.Content, &text); err != nil {
			return fmt.Errorf("text content must be a string: %w", err)
		}
		if text == "" {
			return nil
		}
		if debug {
			log.Printf("[conn:%d] text input start runes=%d", connID, len([]rune(text)))
		}
		if err := typeText(text); err != nil {
			return fmt.Errorf("text input failed: %w", err)
		}
		if debug {
			log.Printf("[conn:%d] text input done", connID)
		}
		return nil
	case "key":
		keys, err := parseKeyContent(msg.Content)
		if err != nil {
			return err
		}
		if len(keys) == 0 {
			return nil
		}
		if debug {
			log.Printf("[conn:%d] key input start keys=%v", connID, keys)
		}
		if err := pressKeys(keys); err != nil {
			return fmt.Errorf("key input failed: %w", err)
		}
		if debug {
			log.Printf("[conn:%d] key input done", connID)
		}
		return nil
	default:
		return fmt.Errorf("unsupported message type %q", msg.Type)
	}
}

func parseKeyContent(content json.RawMessage) ([]string, error) {
	var key string
	if err := json.Unmarshal(content, &key); err == nil {
		key = strings.TrimSpace(key)
		if key == "" {
			return nil, nil
		}
		return []string{key}, nil
	}

	var keys []string
	if err := json.Unmarshal(content, &keys); err != nil {
		return nil, fmt.Errorf("key content must be a string or string array: %w", err)
	}
	cleaned := make([]string, 0, len(keys))
	for _, key := range keys {
		key = strings.TrimSpace(key)
		if key != "" {
			cleaned = append(cleaned, key)
		}
	}
	return cleaned, nil
}

func logHandshake(connID uint64, r *http.Request) {
	log.Printf(
		"[conn:%d] upgrade request method=%s url=%s host=%s remote=%s user_agent=%q origin=%q upgrade=%q connection=%q ws_version=%q ws_protocol=%q ws_extensions=%q x_forwarded_for=%q",
		connID,
		r.Method,
		r.URL.String(),
		r.Host,
		r.RemoteAddr,
		r.UserAgent(),
		r.Header.Get("Origin"),
		r.Header.Get("Upgrade"),
		r.Header.Get("Connection"),
		r.Header.Get("Sec-Websocket-Version"),
		r.Header.Get("Sec-Websocket-Protocol"),
		r.Header.Get("Sec-Websocket-Extensions"),
		r.Header.Get("X-Forwarded-For"),
	)
}

func logReadError(connID uint64, remote string, err error) {
	var closeErr *websocket.CloseError
	if errors.As(err, &closeErr) {
		log.Printf("[conn:%d] websocket closed remote=%s code=%d text=%q err=%v", connID, remote, closeErr.Code, closeErr.Text, err)
		return
	}
	log.Printf("[conn:%d] websocket read failed remote=%s err=%T %v", connID, remote, err, err)
}

func messageTypeName(messageType int) string {
	switch messageType {
	case websocket.TextMessage:
		return "text"
	case websocket.BinaryMessage:
		return "binary"
	case websocket.CloseMessage:
		return "close"
	case websocket.PingMessage:
		return "ping"
	case websocket.PongMessage:
		return "pong"
	default:
		return fmt.Sprintf("unknown(%d)", messageType)
	}
}

func preview(data []byte, limit int) string {
	text := strings.ReplaceAll(string(data), "\n", "\\n")
	text = strings.ReplaceAll(text, "\r", "\\r")
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[:limit]) + "..."
}

func chooseLANIPv4() string {
	addresses := lanIPv4Addresses()
	if len(addresses) == 0 {
		fmt.Println("No LAN IPv4 address found, using 127.0.0.1 for QR code.")
		return "127.0.0.1"
	}
	if len(addresses) == 1 {
		fmt.Printf("Using LAN IP: %s (%s)\n", addresses[0].IP, addresses[0].Interface)
		return addresses[0].IP
	}

	fmt.Println("Multiple LAN IP addresses found. Choose the IP for mobile connection:")
	for i, address := range addresses {
		fmt.Printf("  %d) %s (%s)\n", i+1, address.IP, address.Interface)
	}
	fmt.Printf("Select 1-%d, press Enter for 1: ", len(addresses))

	line, err := bufio.NewReader(os.Stdin).ReadString('\n')
	if err != nil {
		fmt.Printf("\nRead selection failed, using %s (%s).\n", addresses[0].IP, addresses[0].Interface)
		return addresses[0].IP
	}

	choice := strings.TrimSpace(line)
	if choice == "" {
		fmt.Printf("Using %s (%s).\n", addresses[0].IP, addresses[0].Interface)
		return addresses[0].IP
	}

	index, err := strconv.Atoi(choice)
	if err != nil || index < 1 || index > len(addresses) {
		fmt.Printf("Invalid selection %q, using %s (%s).\n", choice, addresses[0].IP, addresses[0].Interface)
		return addresses[0].IP
	}

	selected := addresses[index-1]
	fmt.Printf("Using %s (%s).\n", selected.IP, selected.Interface)
	return selected.IP
}

func lanIPv4Addresses() []networkAddress {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil
	}

	var addresses []networkAddress
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, addr := range addrs {
			ipNet, ok := addr.(*net.IPNet)
			if !ok {
				continue
			}
			ip := ipNet.IP.To4()
			if ip == nil || !isPrivateIPv4(ip) {
				continue
			}
			addresses = append(addresses, networkAddress{
				IP:        ip.String(),
				Interface: iface.Name,
			})
		}
	}

	return addresses
}

func isPrivateIPv4(ip net.IP) bool {
	return ip[0] == 10 ||
		(ip[0] == 172 && ip[1] >= 16 && ip[1] <= 31) ||
		(ip[0] == 192 && ip[1] == 168)
}

func printQRCode(text string) {
	qr, err := qrcode.New(text, qrcode.Medium)
	if err != nil {
		log.Printf("qrcode generation failed: %v", err)
		return
	}

	bitmap := qr.Bitmap()
	for _, row := range bitmap {
		var line strings.Builder
		for _, dark := range row {
			if dark {
				line.WriteString("##")
			} else {
				line.WriteString("  ")
			}
		}
		fmt.Println(line.String())
	}
}
