package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"server-agent/internal/alerts"
	"server-agent/internal/auth"
	"server-agent/internal/docker"
	"server-agent/internal/metrics"
	"server-agent/internal/power"
)

func loadDotEnv(path string) {
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()

	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		v = strings.Trim(strings.TrimSpace(v), `"'`)
		if os.Getenv(k) == "" {
			_ = os.Setenv(k, v)
		}
	}
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func main() {
	loadDotEnv(".env")

	listenAddr := os.Getenv("AGENT_LISTEN")
	if listenAddr == "" {
		listenAddr = "127.0.0.1:8090"
	}

	token := os.Getenv("AGENT_TOKEN")
	if len(token) < 32 {
		log.Fatal("AGENT_TOKEN must be set and at least 32 characters long")
	}

	hostName := strings.TrimSpace(os.Getenv("AGENT_NAME"))
	if hostName == "" {
		hostName, _ = os.Hostname()
	}

	dockerSock := os.Getenv("DOCKER_SOCK")
	if dockerSock == "" {
		dockerSock = "/var/run/docker.sock"
	}
	dockerClient := docker.NewClient(dockerSock)

	_ = metrics.Collect()

	eventsFile := os.Getenv("AGENT_EVENTS_FILE")
	if eventsFile == "" {
		eventsFile = "events.json"
	}
	watcher := alerts.NewWatcher("server", hostName, 20, 15*time.Minute, eventsFile)

	containers := alerts.NewContainerTracker(watcher)

	mux := http.NewServeMux()

	mux.Handle("GET /api/v1/status", auth.Middleware(token, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, metrics.Collect())
	})))

	mux.Handle("GET /api/v1/events", auth.Middleware(token, alerts.EventsHandler(watcher)))

	mux.Handle("GET /api/v1/docker", auth.Middleware(token, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		list, err := dockerClient.ListContainers(r.Context())
		if err != nil {
			writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, list)
	})))

	mux.Handle("POST /api/v1/docker/{id}/{action}", auth.Middleware(token, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		action := r.PathValue("action")
		if err := http.NewResponseController(w).SetWriteDeadline(time.Now().Add(35 * time.Second)); err != nil {
			log.Printf("docker: set deadline: %v", err)
		}
		if action == "stop" || action == "restart" {
			containers.Expect(id)
		}
		if err := dockerClient.Action(r.Context(), id, action); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok", "id": id, "action": action})
	})))

	mux.Handle("POST /api/v1/power/reboot", auth.Middleware(token, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusAccepted, map[string]string{"status": "rebooting"})
		go func() {
			time.Sleep(300 * time.Millisecond)
			if err := power.Execute(power.ActionReboot); err != nil {
				log.Printf("reboot error: %v", err)
			}
		}()
	})))

	mux.Handle("POST /api/v1/power/shutdown", auth.Middleware(token, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusAccepted, map[string]string{"status": "shutting_down"})
		go func() {
			time.Sleep(300 * time.Millisecond)
			if err := power.Execute(power.ActionShutdown); err != nil {
				log.Printf("shutdown error: %v", err)
			}
		}()
	})))

	srv := &http.Server{
		Addr:              listenAddr,
		Handler:           mux,
		ReadHeaderTimeout: 3 * time.Second,
		ReadTimeout:       5 * time.Second,
		WriteTimeout:      5 * time.Second,
		IdleTimeout:       30 * time.Second,
	}

	go func() {
		log.Printf("server-agent listening on %s", listenAddr)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("listen error: %v", err)
		}
	}()

	watchCtx, watchCancel := context.WithCancel(context.Background())
	defer watchCancel()

	go func() {
		ticker := time.NewTicker(10 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-watchCtx.Done():
				return
			case <-ticker.C:
				p := metrics.ReadPower()
				watcher.Observe(alerts.Snapshot{
					AcOnline:       p.ACOnline,
					BatteryPercent: p.BatteryPercent,
					HasBattery:     p.HasBattery,
				}, time.Now())
			}
		}
	}()

	go func() {
		ticker := time.NewTicker(10 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-watchCtx.Done():
				return
			case <-ticker.C:
				list, err := dockerClient.ListContainers(watchCtx)
				if err != nil {
					continue
				}
				states := make([]alerts.ContainerState, 0, len(list))
				for _, c := range list {
					states = append(states, alerts.ContainerState{ID: c.ID, Name: c.Name, State: c.State, Status: c.Status})
				}
				containers.Check(states, time.Now())
			}
		}
	}()

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)
	<-stop

	watchCancel()
	log.Println("shutting down agent...")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = srv.Shutdown(ctx)
}
