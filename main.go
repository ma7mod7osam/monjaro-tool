package main

import (
	"flag"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

const version = "1.2"

func main() {
	noBrowser := flag.Bool("no-browser", false, "لا تفتح المتصفح (للاختبار)")
	flag.Parse()
	dataDir = pickDataDir()
	s := &Server{apks: map[string]*APKInfo{}, token: newToken(), last: time.Now(), demo: newDemoCar(), lib: openLibrary(dataDir), owners: map[string]string{}}
	os.MkdirAll(filepath.Join(dataDir, "logs"), 0o755)
	s.logF, _ = os.OpenFile(filepath.Join(dataDir, "logs", time.Now().Format("2006-01-02")+".txt"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if old, _ := filepath.Glob(filepath.Join(dataDir, "*", "*.tmp")); old != nil {
		for _, p := range old {
			os.Remove(p)
		}
	}
	l, port, err := listen()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	u := fmt.Sprintf("http://127.0.0.1:%d/?t=%s", port, s.token)
	if *noBrowser {
		os.WriteFile(filepath.Join(dataDir, "url.txt"), []byte(u), 0o600)
	} else {
		openBrowser(u)
		go func() { // نغلق البرنامج إذا انغلقت نافذته، وليس أثناء عملية
			for range time.Tick(10 * time.Second) {
				s.mu.Lock()
				idle := !s.busy && time.Since(s.last) > 3*time.Minute
				s.mu.Unlock()
				if idle {
					if r, ok := s.real.(*realADB); ok && r.started {
						r.Exec(10*time.Second, "kill-server")
					}
					os.Exit(0)
				}
			}
		}()
	}
	http.Serve(l, s.handler(port))
}
