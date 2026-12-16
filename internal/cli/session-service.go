package app

import (
	"github.com/ybz21/Roami/internal/application"
	sessionbackend "github.com/ybz21/Roami/internal/session/backend"
)

func (a App) Sessions() application.SessionService {
	return application.NewSessionsWithBackend(a.rt, a.meta(), nil, nil)
}

func (a App) SessionsWithBackend(backend sessionbackend.SessionBackend) application.SessionService {
	return application.NewSessionsWithBackend(a.rt, a.meta(), nil, backend)
}
