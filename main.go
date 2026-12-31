package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"
	_ "time/tzdata"

	"github.com/gin-gonic/gin"

	"traffiqueu/internal/googleapi"
	"traffiqueu/internal/store"
	"traffiqueu/internal/traffic"
)

func main() {
	settings := LoadEnvSettings()
	gin.SetMode(gin.ReleaseMode)

	st, err := store.Open(settings.DBPath)
	if err != nil {
		log.Fatalf("open database: %v", err)
	}
	defer st.Close()

	if n, err := st.MarkInterruptedRunsFailed(context.Background(), time.Now()); err != nil {
		log.Printf("mark interrupted runs: %v", err)
	} else if n > 0 {
		log.Printf("marked %d interrupted run(s) as failed", n)
	}

	routesClient := googleapi.NewRoutesClient(settings.GoogleAPIKey, googleapi.RoutesOptions{})
	placesClient := googleapi.NewPlacesClient(settings.GoogleAPIKey, googleapi.PlacesOptions{})
	trafficSvc := traffic.NewService(st, routesClient, time.Now)

	app, err := NewApp(AppConfig{
		Store:         st,
		OIDC:          settings.OIDC,
		PublicBaseURL: settings.PublicBaseURL,
		SecureCookies: settings.SecureCookies,
		SessionTTL:    settings.SessionTTL,
		GoogleAPIKey:  settings.GoogleAPIKey,
		RoutesClient:  routesClient,
		PlacesClient:  placesClient,
		Traffic:       trafficSvc,
		Version:       Version,
	})
	if err != nil {
		log.Fatalf("initialize app: %v", err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	go trafficSvc.RunLoop(ctx, 10*time.Second)

	server := &http.Server{
		Addr:              ":" + settings.Port,
		Handler:           app.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}
	go func() {
		if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("http server: %v", err)
		}
	}()
	log.Printf("traffiqueu listening on :%s", settings.Port)

	<-ctx.Done()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	_ = server.Shutdown(shutdownCtx)

	done := make(chan struct{})
	go func() {
		trafficSvc.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		log.Printf("timed out waiting for measurement runs to finish")
	}
}
