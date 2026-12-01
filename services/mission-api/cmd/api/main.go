// Command api serves the SentinelGrid Mission API.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/redis/go-redis/v9"

	commandadapter "github.com/croppedeyebrow/sentinel-grid/services/mission-api/internal/commandcontrol/adapter"
	commandapp "github.com/croppedeyebrow/sentinel-grid/services/mission-api/internal/commandcontrol/application"
	pictureadapter "github.com/croppedeyebrow/sentinel-grid/services/mission-api/internal/operationalpicture/adapter"
	pictureapp "github.com/croppedeyebrow/sentinel-grid/services/mission-api/internal/operationalpicture/application"
	picturedomain "github.com/croppedeyebrow/sentinel-grid/services/mission-api/internal/operationalpicture/domain"
	missionadapter "github.com/croppedeyebrow/sentinel-grid/services/mission-api/internal/patrolmission/adapter"
	missionapp "github.com/croppedeyebrow/sentinel-grid/services/mission-api/internal/patrolmission/application"
	"github.com/croppedeyebrow/sentinel-grid/services/mission-api/internal/platform/config"
	"github.com/croppedeyebrow/sentinel-grid/services/mission-api/internal/platform/httpx"
	"github.com/croppedeyebrow/sentinel-grid/services/mission-api/internal/platform/ids"
	"github.com/croppedeyebrow/sentinel-grid/services/mission-api/internal/platform/postgres"
	telemetryadapter "github.com/croppedeyebrow/sentinel-grid/services/mission-api/internal/telemetry/adapter"
	telemetryapp "github.com/croppedeyebrow/sentinel-grid/services/mission-api/internal/telemetry/application"
)

const (
	readHeaderTimeout = 5 * time.Second
	readTimeout       = 15 * time.Second
	writeTimeout      = 15 * time.Second
	shutdownTimeout   = 10 * time.Second
)

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))
	if err := run(logger); err != nil {
		logger.Error("mission-api stopped", slog.Any("error", err))
		os.Exit(1)
	}
}

func run(logger *slog.Logger) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	settings := config.Load()

	pool, err := postgres.NewPool(ctx, settings.PostgresDSN)
	if err != nil {
		return err
	}
	defer pool.Close()

	mux := http.NewServeMux()

	// Telemetry ingest runs alongside the HTTP server: it reads what the
	// gateway published and projects it. The API keeps serving reads if the
	// stream is unreachable, so this failure does not take the service down —
	// the picture reports the ingest path's own state instead.
	telemetryClient, err := redis.ParseURL(settings.RedisURL)
	if err != nil {
		return fmt.Errorf("parse redis url: %w", err)
	}
	streamClient := redis.NewClient(telemetryClient)
	defer func() { _ = streamClient.Close() }()

	// The consumer and the picture know about each other: the consumer
	// announces what it applied, and the picture reports the consumer's intake
	// state. The probe breaks that circle — before the consumer exists it
	// reports UNKNOWN, which is exactly what an unanswered question is.
	probe := &ingestProbe{}

	pictureReader := pictureadapter.NewPostgresReader(pool)
	pictureService := pictureapp.NewService(pictureReader, pictureapp.WithIngestStatus(probe.status))
	pictureadapter.NewHandler(pictureService, pictureReader, logger).Register(mux)

	// The live feed carries what the consumer just applied. The change is
	// re-read through the same reader the endpoint uses, so a pushed unit is
	// the same unit a plain read would return.
	liveService := pictureapp.NewLiveService(pictureReader, pictureapp.WithLiveIngestStatus(probe.status))
	hub := pictureadapter.NewHub(logger)
	defer hub.CloseAll()
	pictureadapter.
		NewLiveHandler(pictureService, liveService, hub, settings.AllowedOrigins, logger).
		Register(mux)

	// Command & Control: the first writes that can move a machine. Control,
	// orders and their effect all go through one service, and every write
	// re-reads the lease inside its own transaction.
	commandRepository := commandadapter.NewPostgresRepository(pool)
	commandService := commandapp.NewService(commandRepository, ids.NewUUID)
	commandadapter.NewHandler(commandService, logger).Register(mux)

	streamReader := telemetryadapter.NewStreamReader(
		streamClient,
		telemetryadapter.StreamConfig{
			Stream:   settings.TelemetryStream,
			Group:    settings.TelemetryGroup,
			Consumer: settings.TelemetryConsumer,
		},
		telemetryapp.NewConsumer(
			telemetryadapter.NewPostgresRepository(pool),
			telemetryapp.WithAnnounce(announceChange(liveService, hub, logger)),
			// Orders ride the telemetry stream, so what became of them is
			// applied by the service that owns command state.
			telemetryapp.WithCommandReports(commandapp.NewStreamReports(commandService)),
		),
		logger,
	)
	probe.reader = streamReader

	missionRepository := missionadapter.NewPostgresRepository(pool)
	missionadapter.
		NewHandler(missionapp.NewService(missionRepository, ids.NewUUID), logger).
		Register(mux)

	// The intake state is also watched on a timer, because the case that
	// matters most produces no applies at all: when ingest breaks, nothing
	// arrives, so a change announced only by applying would never be
	// announced.
	go watchIngest(ctx, liveService, hub, logger)

	go func() {
		logger.Info("telemetry consumer starting",
			slog.String("stream", settings.TelemetryStream),
			slog.String("group", settings.TelemetryGroup))
		if err := streamReader.Run(ctx); err != nil {
			logger.Error("telemetry consumer stopped", slog.Any("error", err))
		}
	}()

	server := &http.Server{
		Addr: ":" + settings.APIPort,
		// Every request gets an id and one log line; the cross-origin rules
		// are applied once for the whole service.
		Handler:           httpx.WithRequestLog(httpx.WithCORS(mux, settings.AllowedOrigins), logger),
		ReadHeaderTimeout: readHeaderTimeout,
		ReadTimeout:       readTimeout,
		WriteTimeout:      writeTimeout,
	}

	serverFailed := make(chan error, 1)
	go func() {
		logger.Info("mission-api listening", slog.String("address", "http://localhost:"+settings.APIPort))
		if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			serverFailed <- err
		}
	}()

	select {
	case err := <-serverFailed:
		return err
	case <-ctx.Done():
		logger.Info("shutdown signal received")
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	return server.Shutdown(shutdownCtx)
}

// ingestProbe translates the stream reader's account of itself into the fact
// the Operational Picture publishes. The translation lives here so the
// telemetry adapter does not have to know about the picture's domain, and the
// indirection lets the picture be wired before the consumer that feeds it.
type ingestProbe struct {
	reader *telemetryadapter.StreamReader
}

func (p *ingestProbe) status() picturedomain.Ingest {
	if p.reader == nil {
		return picturedomain.Ingest{State: picturedomain.IngestUnknown}
	}

	status := p.reader.Status()
	switch {
	case !status.Known:
		return picturedomain.Ingest{State: picturedomain.IngestUnknown, LastEventAt: status.LastEventAt}
	case status.Reachable:
		return picturedomain.Ingest{State: picturedomain.IngestReceiving, LastEventAt: status.LastEventAt}
	default:
		return picturedomain.Ingest{State: picturedomain.IngestNotReceiving, LastEventAt: status.LastEventAt}
	}
}

// announceChange pushes what the consumer just applied.
//
// Announcing never fails an apply: the projection and the receipt are already
// stored, and a console that missed a push recovers on its next snapshot.
func announceChange(
	live *pictureapp.LiveService,
	hub *pictureadapter.Hub,
	logger *slog.Logger,
) telemetryapp.Announce {
	return func(ctx context.Context, unitID string) {
		if hub.Subscribers() == 0 {
			// Nobody is watching, so there is nothing to tell and no reason to
			// read the unit back.
			return
		}

		change, err := live.UnitsChanged(ctx, []string{unitID})
		if err != nil {
			logger.WarnContext(ctx, "live feed could not read a changed unit",
				slog.String("unit", unitID), slog.Any("error", err))
			return
		}
		if ingest := live.IngestChange(); ingest != nil {
			change.Ingest = ingest
		}

		hub.Broadcast(change, time.Now().UTC())
	}
}

// watchIngest announces the platform's intake changing state.
func watchIngest(
	ctx context.Context,
	live *pictureapp.LiveService,
	hub *pictureadapter.Hub,
	logger *slog.Logger,
) {
	const every = 2 * time.Second

	ticker := time.NewTicker(every)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if hub.Subscribers() == 0 {
				continue
			}
			ingest := live.IngestChange()
			if ingest == nil {
				continue
			}
			logger.InfoContext(ctx, "live feed reporting intake change",
				slog.String("state", string(ingest.Reported())))
			hub.Broadcast(pictureapp.IngestOnly(*ingest), time.Now().UTC())
		}
	}
}
