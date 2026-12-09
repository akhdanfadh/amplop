package main

import (
	"net"

	"amplop/internal/infra/config"
)

// listenOn reads the settings, then listens on their address, so a
// missing setting or a busy port fails before anything starts. It returns
// the settings and the listener, or the first error.
func listenOn() (config.Config, net.Listener, error) {
	cfg, err := config.Load()
	if err != nil {
		return config.Config{}, nil, err
	}
	listener, err := net.Listen("tcp", cfg.HTTPAddr)
	if err != nil {
		return config.Config{}, nil, err
	}
	return cfg, listener, nil
}
