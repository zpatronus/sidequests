package main

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/zpatronus/sidequests/internal/abracada"
	"github.com/zpatronus/sidequests/internal/avalon"
	"github.com/zpatronus/sidequests/internal/blindbox"
	"github.com/zpatronus/sidequests/internal/dashboard"
	"github.com/zpatronus/sidequests/internal/drawguess"
	"github.com/zpatronus/sidequests/internal/formulawar"
	"github.com/zpatronus/sidequests/internal/identity"
	"github.com/zpatronus/sidequests/internal/offercall"
	"github.com/zpatronus/sidequests/internal/onenight"
	"github.com/zpatronus/sidequests/internal/roomdb"
	"github.com/zpatronus/sidequests/internal/secrethitler"
	"github.com/zpatronus/sidequests/internal/soup"
	"github.com/zpatronus/sidequests/internal/tablegames"
	"github.com/zpatronus/sidequests/internal/undercover"
)

//go:embed web/*
var web embed.FS

func handler() http.Handler {
	return mountGames(context.Background(), nil, nil, nil)
}

func persistentHandler(ctx context.Context, db *roomdb.Store) (http.Handler, error) {
	magic, err := abracada.PersistentHandler(ctx, db)
	if err != nil {
		return nil, err
	}
	hitler, err := secrethitler.PersistentHandler(ctx, db)
	if err != nil {
		return nil, err
	}
	return mountGames(ctx, magic, hitler, db), nil
}

func mountGames(ctx context.Context, magic, hitler http.Handler, db *roomdb.Store) http.Handler {
	mux := http.NewServeMux()
	var databaseSize func() (int64, error)
	if db != nil {
		databaseSize = db.SizeBytes
	}
	dashboard.Register(mux, databaseSize)
	for _, g := range []struct {
		prefix, name string
		client       fs.FS
	}{{"/one-night-werewolf", "onenight", onenight.Client()}, {"/god-of-avalon", "avalon", avalon.Client()}} {
		mux.Handle(g.prefix+"/", http.StripPrefix(g.prefix, tablegames.Handler(ctx, g.name, db, g.client)))
	}
	roomAuth := identity.New()
	if magic == nil {
		magic = roomAuth.Wrap("abracada", "abr_", abracada.Handler())
	}
	if hitler == nil {
		hitler = roomAuth.Wrap("secret-hitler", "sh_", secrethitler.Handler())
	}
	mux.HandleFunc("/identity.js", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/javascript")
		data, _ := web.ReadFile("web/identity.js")
		w.Write(data)
	})
	mux.HandleFunc("/abracada", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/abracada/", 301) })
	mux.Handle("/abracada/", http.StripPrefix("/abracada", magic))
	mux.HandleFunc("/formula-war", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/formula-war/", http.StatusMovedPermanently)
	})
	mux.Handle("/formula-war/", http.StripPrefix("/formula-war", roomAuth.Wrap("formula-war", "", formulawar.Handler("/formula-war"))))
	mux.HandleFunc("/undercover", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/undercover/", http.StatusMovedPermanently)
	})
	mux.Handle("/undercover/", http.StripPrefix("/undercover", roomAuth.Wrap("undercover", "undercover_", undercover.Handler())))
	mux.HandleFunc("/secret-hitler", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/secret-hitler/", http.StatusMovedPermanently)
	})
	mux.Handle("/secret-hitler/", http.StripPrefix("/secret-hitler", hitler))
	mux.HandleFunc("GET /soup", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/soup/", http.StatusMovedPermanently)
	})
	mux.Handle("/soup/", http.StripPrefix("/soup", soup.Handler(os.Getenv("GROQ_LLM_API_KEYS"), os.Getenv("SOUP_SESSION_SECRET"))))
	mux.Handle("/offer-call/", http.StripPrefix("/offer-call", offercall.Handler(ctx, os.Getenv("OFFER_CALL_SUPABASE_URL"), os.Getenv("OFFER_CALL_SUPABASE_SECRET_KEY"))))
	mux.Handle("/draw-guess/", http.StripPrefix("/draw-guess", drawguess.Handler(ctx, db)))
	mux.Handle("/blind-box/", http.StripPrefix("/blind-box", blindbox.Handler(ctx, db, os.Getenv("BLIND_BOX_TRUST_CF_IP") == "1")))
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("ok\n")) })
	if os.Getenv("SIDEQUESTS_IP_PROBE") == "1" {
		mux.HandleFunc("GET /_diag/client-ip", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("Content-Type", "application/json")
			fields := map[string]any{
				"RemoteAddr":           r.RemoteAddr,
				"Method":               r.Method,
				"Path":                 r.URL.Path,
				"Host":                 r.Host,
				"Protocol":             r.Proto,
				"TLS":                  r.TLS != nil,
				"CookiePresent":        len(r.Header.Values("Cookie")) > 0,
				"AuthorizationPresent": len(r.Header.Values("Authorization")) > 0,
			}
			for _, name := range []string{
				"Forwarded", "X-Forwarded-For", "X-Forwarded-Host", "X-Forwarded-Port", "X-Forwarded-Proto",
				"X-Real-IP", "CF-Connecting-IP", "True-Client-IP", "CF-Ray", "CF-IPCountry", "Via", "X-Request-ID",
				"User-Agent", "Accept", "Accept-Language", "Accept-Encoding", "Origin", "Sec-CH-UA",
				"Sec-CH-UA-Mobile", "Sec-CH-UA-Platform", "Sec-Fetch-Site", "Sec-Fetch-Mode", "Sec-Fetch-Dest",
			} {
				if values := r.Header.Values(name); len(values) > 0 {
					fields[name] = values
				}
			}
			json.NewEncoder(w).Encode(fields)
		})
	}
	files, _ := fs.Sub(web, "web")
	static := http.FileServer(http.FS(files))
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" && r.URL.Path != "/style.css" && r.URL.Path != "/favicon.png" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; object-src 'none'; frame-ancestors 'none'")
		static.ServeHTTP(w, r)
	})
	return mux
}

func openGameHandler(ctx context.Context, dataDir string) (http.Handler, *roomdb.Store, error) {
	memoryHandler := func() http.Handler {
		return mountGames(ctx, abracada.MemoryHandler(ctx), secrethitler.MemoryHandler(ctx), nil)
	}
	if os.Getenv("SIDEQUESTS_STORAGE") == "memory" {
		return memoryHandler(), nil, nil
	}
	db, err := roomdb.Open(filepath.Join(dataDir, "sidequests.sqlite3"))
	if errors.Is(err, roomdb.ErrInUse) || errors.Is(err, roomdb.ErrSchema) {
		return nil, nil, err
	}
	if err != nil {
		log.Printf("SQLite unavailable, using in-memory rooms: %v", err)
		return memoryHandler(), nil, nil
	}
	app, err := persistentHandler(ctx, db)
	if err != nil {
		db.Close()
		return nil, nil, err
	}
	return app, db, nil
}

func main() {
	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}
	dataDir := os.Getenv("SIDEQUESTS_DATA_DIR")
	if dataDir == "" {
		dataDir = "/data"
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	app, db, err := openGameHandler(ctx, dataDir)
	if err != nil {
		log.Fatal(err)
	}
	if db != nil {
		defer db.Close()
	}
	server := &http.Server{Addr: ":" + port, Handler: app, BaseContext: func(net.Listener) context.Context { return ctx }, ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 60 * time.Second}
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := server.Shutdown(shutdown); err != nil {
			log.Printf("shutdown: %v", err)
		}
	}()
	log.Printf("sidequests listening on %s", server.Addr)
	if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatal(err)
	}
	<-stopped
}
