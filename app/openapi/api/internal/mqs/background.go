package mqs

import (
	"context"
	"time"

	"github.com/hellopoisonx/aim/app/openapi/api/internal/svc"
	"github.com/zeromicro/go-zero/core/logc"
)

type dispatcherService struct {
	ctx      context.Context
	cancel   context.CancelFunc
	svcCtx   *svc.ServiceContext
	interval time.Duration
}

func newDispatcherService(svcCtx *svc.ServiceContext, intervalMs int) *dispatcherService {
	ctx, cancel := context.WithCancel(context.Background())
	return &dispatcherService{ctx: ctx, cancel: cancel, svcCtx: svcCtx, interval: time.Duration(intervalMs) * time.Millisecond}
}

func (s *dispatcherService) Start() {
	ticker := time.NewTicker(s.interval)
	defer ticker.Stop()
	for {
		s.dispatch()
		select {
		case <-s.ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (s *dispatcherService) Stop() {
	if s == nil || s.cancel == nil {
		return
	}
	s.cancel()
}

func (s *dispatcherService) dispatch() {
	if s.svcCtx == nil || s.svcCtx.Delivery == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if _, err := s.svcCtx.Delivery.DispatchOnce(ctx); err != nil {
		logc.Alert(ctx, "openapi webhook dispatcher poll failed: "+err.Error())
	}
}

type reconcilerService struct {
	ctx      context.Context
	cancel   context.CancelFunc
	svcCtx   *svc.ServiceContext
	interval time.Duration
}

func newReconcilerService(svcCtx *svc.ServiceContext, intervalSeconds int) *reconcilerService {
	ctx, cancel := context.WithCancel(context.Background())
	return &reconcilerService{ctx: ctx, cancel: cancel, svcCtx: svcCtx, interval: time.Duration(intervalSeconds) * time.Second}
}

func (s *reconcilerService) Start() {
	ticker := time.NewTicker(s.interval)
	defer ticker.Stop()
	for {
		s.reconcile()
		select {
		case <-s.ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (s *reconcilerService) Stop() {
	if s == nil || s.cancel == nil {
		return
	}
	s.cancel()
}

func (s *reconcilerService) reconcile() {
	if s.svcCtx == nil || s.svcCtx.OpenAPI == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := s.svcCtx.OpenAPI.ReconcileOnce(ctx); err != nil {
		logc.Alert(ctx, "openapi lifecycle reconcile failed: "+err.Error())
	}
}
