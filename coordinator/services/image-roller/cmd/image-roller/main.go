// image-roller brings the images that the main branch names to the cluster. A CronJob
// starts it (infra/k8s/base/image-roller, docs/operator/image-roller.md) twice in one pod:
//
//	image-roller roll   does one round
//	image-roller watch  the version before; puts itself back when the new one cannot
//
//	POD_NAME   the name of this pod
//	POD_IMAGE  the image of its container image-roller
//
// It ends with 0 when everything runs the image of main, with 1 when something is not
// done, with 2 when it is started wrongly, and with 3 when a person holds it.
package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"

	"github.com/iogrid/iogrid/coordinator/services/image-roller/internal/roller"
)

func main() { os.Exit(run(os.Args[1:])) }

func run(args []string) int {
	log := slog.New(slog.NewJSONHandler(os.Stdout, nil)).With(slog.String("service", "image-roller"))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, roller.RunTime)
	defer cancel()

	cluster, err := roller.InCluster()
	if err != nil {
		log.Error("this is not a pod with a service account", slog.String("error", err.Error()))
		return 2
	}
	r := &roller.Roller{
		Cluster: cluster,
		GitHub:  &http.Client{CheckRedirect: roller.NoRedirect},
		Pod:     os.Getenv("POD_NAME"),
		Image:   os.Getenv("POD_IMAGE"),
		Log:     log,
	}
	if len(args) != 1 || r.Pod == "" || r.Image == "" {
		log.Error("usage: POD_NAME=<name> POD_IMAGE=<image> image-roller roll|watch")
		return 2
	}
	switch args[0] {
	case "roll":
		err = r.Roll(ctx)
	case "watch":
		err = r.Watch(ctx)
	default:
		log.Error("usage: POD_NAME=<name> POD_IMAGE=<image> image-roller roll|watch")
		return 2
	}
	var held *roller.HeldError
	switch {
	case errors.As(err, &held):
		log.Warn(err.Error())
		return 3
	case err != nil:
		log.Error(err.Error())
		return 1
	}
	log.Info("done", slog.String("command", args[0]))
	return 0
}
