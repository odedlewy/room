// סנאפ: שרת מקומי לרשת הכיתה (בלי אינטרנט).
// לחיצה כפולה: מפעיל שרת קטן במחשב של המורה ופותח את מסך המורה בדפדפן.
// הטלפונים נכנסים דרך הנתב אל כתובת המחשב, וההודעות עוברות כאן במקום בשירות שבענן.
// השאלונים נשמרים בתיקייה "שאלונים" שליד הקובץ הזה.
package main

import (
	"bufio"
	"bytes"
	"embed"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"log"
	"mime"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/gorilla/websocket"
)

//go:embed web
var webFS embed.FS

const (
	settingsName = "הגדרות רשת.txt"
	quizDirName  = "שאלונים"
	trashName    = "נמחקו"
)

var (
	baseDir  string
	quizDir  string
	port     int
	online   atomic.Bool
	settings = map[string]string{}
	pageHTML []byte
)

func main() {
	exe, err := os.Executable()
	if err == nil {
		exe, _ = filepath.EvalSymlinks(exe)
		baseDir = filepath.Dir(exe)
	} else {
		baseDir, _ = os.Getwd()
	}
	if d := os.Getenv("SNAAAP_DIR"); d != "" {
		baseDir = d
	}
	logFile, _ := os.OpenFile(filepath.Join(os.TempDir(), "snaaap-log.txt"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0644)
	if logFile != nil {
		log.SetOutput(io.MultiWriter(os.Stderr, logFile))
	}
	quizDir = filepath.Join(baseDir, quizDirName)
	_ = os.MkdirAll(quizDir, 0755)
	loadSettings()

	// כבר פועל? רק פותחים את הדפדפן
	for _, p := range candidatePorts() {
		if isSnaaap(p) {
			openBrowser(fmt.Sprintf("http://localhost:%d/?moreh", p))
			return
		}
	}
	var ln net.Listener
	for _, p := range candidatePorts() {
		ln, err = net.Listen("tcp", fmt.Sprintf(":%d", p))
		if err == nil {
			port = p
			break
		}
	}
	if ln == nil {
		alert("סנאפ", "לא הצלחתי להפעיל את השרת המקומי (כל הפתחים תפוסים). נסו להפעיל מחדש את המחשב.")
		return
	}
	pageHTML = buildPage()
	go watchInternet()

	mux := http.NewServeMux()
	mux.HandleFunc("/api/ping", func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "snaaap") })
	mux.HandleFunc("/api/info", handleInfo)
	mux.HandleFunc("/api/quizzes", handleQuizList)
	mux.HandleFunc("/api/quizzes/", handleQuizFile)
	mux.HandleFunc("/ws", handleWS)
	mux.HandleFunc("/", handleStatic)
	log.Printf("סנאפ פועל על פתח %d, תיקייה %s", port, baseDir)
	if os.Getenv("SNAAAP_NO_BROWSER") == "" {
		go func() {
			time.Sleep(300 * time.Millisecond)
			openBrowser(fmt.Sprintf("http://localhost:%d/?moreh", port))
		}()
	}
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	log.Println(srv.Serve(ln))
}

func candidatePorts() []int {
	if p := settings["פורט"]; p != "" {
		var n int
		if _, err := fmt.Sscan(p, &n); err == nil && n > 0 && n < 65536 {
			return []int{n}
		}
	}
	return []int{80, 8080, 8000, 8888}
}

func isSnaaap(p int) bool {
	c := http.Client{Timeout: 700 * time.Millisecond}
	r, err := c.Get(fmt.Sprintf("http://127.0.0.1:%d/api/ping", p))
	if err != nil {
		return false
	}
	defer r.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(r.Body, 20))
	return string(b) == "snaaap"
}

/* ---------- קובץ ההגדרות ---------- */

const settingsTemplate = "# הגדרות סנאפ לרשת הכיתה\r\n" +
	"# שם הרשת והסיסמה של הנתב. משמשים לקוד הסריקה שמחבר את הטלפונים לרשת.\r\n" +
	"שם רשת=snaaap\r\n" +
	"סיסמה=\r\n" +
	"# אם המחשב מציג כתובת לא נכונה, אפשר לכתוב אותה כאן, למשל: כתובת=192.168.0.100\r\n" +
	"כתובת=\r\n"

func loadSettings() {
	p := filepath.Join(baseDir, settingsName)
	b, err := os.ReadFile(p)
	if err != nil {
		_ = os.WriteFile(p, []byte(settingsTemplate), 0644)
		b = []byte(settingsTemplate)
	}
	b = bytes.TrimPrefix(b, []byte("\xef\xbb\xbf"))
	sc := bufio.NewScanner(bytes.NewReader(b))
	for sc.Scan() {
		l := strings.TrimSpace(sc.Text())
		if l == "" || strings.HasPrefix(l, "#") {
			continue
		}
		if i := strings.Index(l, "="); i > 0 {
			settings[strings.TrimSpace(l[:i])] = strings.TrimSpace(l[i+1:])
		}
	}
}

/* ---------- בדיקת אינטרנט ---------- */

func watchInternet() {
	if os.Getenv("SNAAAP_FORCE_ONLINE") != "" {
		online.Store(true)
		return
	}
	if os.Getenv("SNAAAP_FORCE_OFFLINE") != "" {
		return
	}
	check := func() bool {
		ok := 0
		var wg sync.WaitGroup
		var mu sync.Mutex
		for _, h := range []string{"main.realtime.ably.net:443", "odedlewy.github.io:443"} {
			wg.Add(1)
			go func(h string) {
				defer wg.Done()
				c, err := net.DialTimeout("tcp", h, 2500*time.Millisecond)
				if err == nil {
					c.Close()
					mu.Lock()
					ok++
					mu.Unlock()
				}
			}(h)
		}
		wg.Wait()
		return ok == 2
	}
	for {
		online.Store(check())
		time.Sleep(5 * time.Second)
	}
}

/* ---------- כתובות המחשב ברשת ---------- */

func lanIPs() []string {
	if a := settings["כתובת"]; a != "" {
		return []string{a}
	}
	type cand struct {
		ip    string
		score int
	}
	var list []cand
	ifs, _ := net.Interfaces()
	for _, it := range ifs {
		if it.Flags&net.FlagUp == 0 || it.Flags&net.FlagLoopback != 0 {
			continue
		}
		name := strings.ToLower(it.Name)
		virtual := false
		for _, v := range []string{"vethernet", "virtual", "vmware", "vbox", "hyper-v", "docker", "wsl", "loopback", "bluetooth", "tailscale", "zerotier", "vpn", "tap", "tun"} {
			if strings.Contains(name, v) {
				virtual = true
			}
		}
		addrs, _ := it.Addrs()
		for _, a := range addrs {
			ipn, ok := a.(*net.IPNet)
			if !ok || ipn.IP.To4() == nil || !ipn.IP.IsPrivate() {
				continue
			}
			ip := ipn.IP.To4()
			s := 0
			if !virtual {
				s += 100
			}
			if strings.Contains(name, "ethernet") || strings.HasPrefix(name, "eth") || strings.HasPrefix(name, "en") {
				s += 20 // המחשב מחובר לנתב בכבל
			}
			if ip[0] == 192 && ip[1] == 168 {
				s += 10
				if ip[2] == 56 {
					s -= 50 // כתובת טיפוסית של מכונה וירטואלית
				}
			}
			list = append(list, cand{ip.String(), s})
		}
	}
	sort.SliceStable(list, func(i, j int) bool { return list[i].score > list[j].score })
	out := []string{}
	for _, c := range list {
		out = append(out, c.ip)
	}
	return out
}

func isLocalReq(r *http.Request) bool {
	h, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return false
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	json.NewEncoder(w).Encode(v)
}

func handleInfo(w http.ResponseWriter, r *http.Request) {
	if !isLocalReq(r) {
		http.Error(w, "forbidden", 403)
		return
	}
	writeJSON(w, map[string]any{
		"ips":    lanIPs(),
		"port":   port,
		"online": online.Load(),
		"ssid":   settings["שם רשת"],
		"pass":   settings["סיסמה"],
		"folder": quizDir,
	})
}

/* ---------- תיקיית השאלונים (רק מהמחשב עצמו) ---------- */

func validName(n string) bool {
	if n == "" || len(n) > 200 || !utf8.ValidString(n) || strings.ContainsAny(n, `\/:*?"<>|`) || strings.HasPrefix(n, ".") || strings.HasPrefix(n, "~$") {
		return false
	}
	l := strings.ToLower(n)
	return strings.HasSuffix(l, ".xlsx") || strings.HasSuffix(l, ".zip")
}

func handleQuizList(w http.ResponseWriter, r *http.Request) {
	if !isLocalReq(r) {
		http.Error(w, "forbidden", 403)
		return
	}
	_ = os.MkdirAll(quizDir, 0755)
	ents, err := os.ReadDir(quizDir)
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	type item struct {
		Name  string `json:"name"`
		Mtime int64  `json:"mtime"`
		Size  int64  `json:"size"`
	}
	out := []item{}
	for _, e := range ents {
		if e.IsDir() || !validName(e.Name()) {
			continue
		}
		fi, err := e.Info()
		if err != nil {
			continue
		}
		out = append(out, item{e.Name(), fi.ModTime().UnixMilli(), fi.Size()})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Mtime < out[j].Mtime })
	writeJSON(w, out)
}

func handleQuizFile(w http.ResponseWriter, r *http.Request) {
	if !isLocalReq(r) {
		http.Error(w, "forbidden", 403)
		return
	}
	name := strings.TrimPrefix(r.URL.Path, "/api/quizzes/")
	if !validName(name) {
		http.Error(w, "bad name", 400)
		return
	}
	p := filepath.Join(quizDir, name)
	switch r.Method {
	case http.MethodGet:
		w.Header().Set("Cache-Control", "no-store")
		http.ServeFile(w, r, p)
	case http.MethodPut:
		_ = os.MkdirAll(quizDir, 0755)
		tmp, err := os.CreateTemp(quizDir, ".saving-*")
		if err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		_, err = io.Copy(tmp, io.LimitReader(r.Body, 200<<20))
		if err == nil {
			err = tmp.Sync()
		}
		cerr := tmp.Close()
		if err == nil {
			err = cerr
		}
		if err == nil {
			err = replaceFile(tmp.Name(), p)
		}
		if err != nil {
			os.Remove(tmp.Name())
			http.Error(w, err.Error(), 500)
			return
		}
		var mt int64
		if fi, e := os.Stat(p); e == nil {
			mt = fi.ModTime().UnixMilli()
		}
		writeJSON(w, map[string]any{"ok": true, "mtime": mt})
	case http.MethodDelete:
		if _, err := os.Stat(p); err != nil {
			writeJSON(w, map[string]any{"ok": true})
			return
		}
		var err error
		if r.URL.Query().Get("trash") != "" {
			// מחיקה = העברה לתיקיית "נמחקו", אפשר להחזיר משם
			td := filepath.Join(quizDir, trashName)
			_ = os.MkdirAll(td, 0755)
			dst := filepath.Join(td, name)
			if _, e := os.Stat(dst); e == nil {
				ext := filepath.Ext(name)
				dst = filepath.Join(td, strings.TrimSuffix(name, ext)+" "+time.Now().Format("2006-01-02 15-04-05")+ext)
			}
			err = os.Rename(p, dst)
		} else {
			err = os.Remove(p)
		}
		if err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		writeJSON(w, map[string]any{"ok": true})
	default:
		http.Error(w, "method", 405)
	}
}

func replaceFile(src, dst string) error {
	var err error
	for i := 0; i < 5; i++ { // בווינדוס קובץ פתוח (למשל באקסל) נועל את ההחלפה לרגע
		if err = os.Rename(src, dst); err == nil {
			return nil
		}
		time.Sleep(200 * time.Millisecond)
	}
	return err
}

/* ---------- הדף והספריות ---------- */

func buildPage() []byte {
	b, err := os.ReadFile(filepath.Join(baseDir, "index.html"))
	// דף ישן, בלי תמיכה ברשת הכיתה, לא ישמש: אז משתמשים בדף שבתוך התוכנה
	if err != nil || !bytes.Contains(b, []byte("SNAAAP_LOCAL")) {
		b, _ = webFS.ReadFile("web/index.html")
		log.Println("משתמש בדף המובנה")
	} else {
		log.Println("משתמש בדף מהתיקייה")
	}
	s := string(b)
	rep := []struct{ from, to string }{
		{`<link rel="preconnect" href="https://fonts.googleapis.com">`, ``},
		{`https://fonts.googleapis.com/css2?family=Rubik:wght@400;500;700;800;900&display=swap`, `/lib/rubik.css`},
		{`https://cdn.jsdelivr.net/npm/@ably/pubsub-device@3.2.0/dist/cdn/ably.min.js`, `/lib/ably.min.js`},
		{`https://cdn.jsdelivr.net/npm/qrcode-generator@2.0.4/dist/qrcode.js`, `/lib/qrcode.js`},
	}
	for _, x := range rep {
		if !strings.Contains(s, x.from) {
			log.Println("לא נמצא בדף:", x.from)
		}
		s = strings.Replace(s, x.from, x.to, 1)
	}
	s = strings.Replace(s, "<head>", "<head>\n<script>window.SNAAAP_LOCAL=true</script>", 1)
	return []byte(s)
}

func handleStatic(w http.ResponseWriter, r *http.Request) {
	p := strings.TrimPrefix(r.URL.Path, "/")
	if p == "" || p == "index.html" || p == "snaaap/" || p == "snaaap/index.html" {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.Write(pageHTML)
		return
	}
	if strings.Contains(p, "..") {
		http.NotFound(w, r)
		return
	}
	b, err := fs.ReadFile(webFS, "web/"+p)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if t := mime.TypeByExtension(filepath.Ext(p)); t != "" {
		w.Header().Set("Content-Type", t)
	}
	w.Header().Set("Cache-Control", "max-age=86400")
	w.Write(b)
}

/* ---------- העברת הודעות בין מסך המורה לטלפונים ---------- */

// כל חיבור כותב מתור משלו, כדי שההודעות יגיעו בסדר שבו נשלחו
type conn struct {
	ws   *websocket.Conn
	out  chan []byte
	once sync.Once
}

func newConn(ws *websocket.Conn) *conn {
	c := &conn{ws: ws, out: make(chan []byte, 256)}
	go func() {
		t := time.NewTicker(20 * time.Second)
		defer t.Stop()
		for {
			var err error
			select {
			case b, ok := <-c.out:
				if !ok {
					return
				}
				ws.SetWriteDeadline(time.Now().Add(5 * time.Second))
				err = ws.WriteMessage(websocket.TextMessage, b)
			case <-t.C:
				ws.SetWriteDeadline(time.Now().Add(5 * time.Second))
				err = ws.WriteMessage(websocket.PingMessage, nil)
			}
			if err != nil {
				ws.Close()
				for range c.out {
				}
				return
			}
		}
	}()
	return c
}

func (c *conn) send(b []byte) {
	defer func() { recover() }() // התור כבר נסגר
	select {
	case c.out <- b:
	default:
		c.ws.Close() // טלפון שלא קורא בכלל
	}
}

func (c *conn) stop() { c.once.Do(func() { close(c.out) }) }

type room struct {
	host   *conn
	phones map[string]*conn
}

var (
	roomsMu sync.Mutex
	rooms   = map[string]*room{}
	upg     = websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }, ReadBufferSize: 4096, WriteBufferSize: 4096}
)

func getRoom(code string) *room {
	rm := rooms[code]
	if rm == nil {
		rm = &room{phones: map[string]*conn{}}
		rooms[code] = rm
	}
	return rm
}

func cleanRoom(code string) {
	if rm := rooms[code]; rm != nil && rm.host == nil && len(rm.phones) == 0 {
		delete(rooms, code)
	}
}

func handleWS(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	role, code, pid := q.Get("role"), q.Get("code"), q.Get("pid")
	if len(code) != 4 || (role != "host" && role != "phone") || (role == "phone" && (pid == "" || len(pid) > 40)) {
		http.Error(w, "bad", 400)
		return
	}
	if role == "host" && !isLocalReq(r) {
		http.Error(w, "forbidden", 403)
		return
	}
	ws, err := upg.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	c := newConn(ws)
	defer c.stop()
	ws.SetReadLimit(64 << 10)
	ws.SetReadDeadline(time.Now().Add(60 * time.Second))
	ws.SetPongHandler(func(string) error { ws.SetReadDeadline(time.Now().Add(60 * time.Second)); return nil })

	roomsMu.Lock()
	rm := getRoom(code)
	if role == "host" {
		old := rm.host
		rm.host = c
		roomsMu.Unlock()
		if old != nil {
			old.ws.Close()
		}
		c.send([]byte(`{"ok":1}`))
	} else {
		if rm.host == nil {
			cleanRoom(code)
			roomsMu.Unlock()
			c.send([]byte(`{"nohost":1}`))
			time.Sleep(200 * time.Millisecond)
			ws.Close()
			return
		}
		old := rm.phones[pid]
		rm.phones[pid] = c
		roomsMu.Unlock()
		if old != nil {
			old.ws.Close()
		}
		c.send([]byte(`{"ok":1}`))
	}

	for {
		_, msg, err := ws.ReadMessage()
		if err != nil {
			break
		}
		ws.SetReadDeadline(time.Now().Add(60 * time.Second))
		if role == "host" {
			var m struct {
				To string          `json:"to"`
				D  json.RawMessage `json:"d"`
			}
			if json.Unmarshal(msg, &m) != nil || len(m.D) == 0 {
				continue
			}
			roomsMu.Lock()
			var targets []*conn
			if m.To == "*" {
				for _, p := range rm.phones {
					targets = append(targets, p)
				}
			} else if p := rm.phones[m.To]; p != nil {
				targets = append(targets, p)
			}
			roomsMu.Unlock()
			for _, t := range targets {
				t.send(m.D)
			}
		} else {
			if !json.Valid(msg) {
				continue
			}
			roomsMu.Lock()
			h := rm.host
			roomsMu.Unlock()
			if h != nil {
				out, _ := json.Marshal(map[string]any{"from": pid, "d": json.RawMessage(msg)})
				h.send(out)
			}
		}
	}
	ws.Close()

	roomsMu.Lock()
	if role == "host" {
		if rm.host == c {
			rm.host = nil
		}
	} else if rm.phones[pid] == c {
		delete(rm.phones, pid)
		if h := rm.host; h != nil {
			out, _ := json.Marshal(map[string]string{"leave": pid})
			h.send(out)
		}
	}
	cleanRoom(code)
	roomsMu.Unlock()
}
