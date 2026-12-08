// Command gpx_gfctl is the backend of the gfctl Grafana app plugin: device login for the gfctl CLI.
package main

import (
	"os"

	"github.com/grafana/grafana-plugin-sdk-go/backend/app"
	"github.com/grafana/grafana-plugin-sdk-go/backend/log"

	"github.com/nethinwei/gfctl/internal/protocol"
)

func main() {
	if err := app.Manage(protocol.PluginID, newApp, app.ManageOpts{}); err != nil {
		log.DefaultLogger.Error(err.Error())
		os.Exit(1)
	}
}
