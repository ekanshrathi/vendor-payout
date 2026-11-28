package handler

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"

	"github.com/labstack/echo/v4"

	"vendor-payout/internal/domain"
	"vendor-payout/internal/service"
)

type Handler struct{ svc *service.Service }

func New(svc *service.Service) *Handler { return &Handler{svc: svc} }

func (h *Handler) Register(e *echo.Echo) {
	e.GET("/health", func(c echo.Context) error { return c.String(http.StatusOK, "OK") })
	e.POST("/shipments/upload", h.Upload)
	e.POST("/payouts/calculate", h.Calculate)
	e.GET("/payouts", h.List)
	e.POST("/payouts/:id/approve", h.Approve)
	e.POST("/payouts/:id/send", h.Send)
}

// respondError is the ONE place where errors become HTTP status codes.
func respondError(c echo.Context, err error) error {
	switch {
	case errors.Is(err, domain.ErrBadInput):
		return c.JSON(http.StatusBadRequest, map[string]string{"error": err.Error()})
	case errors.Is(err, domain.ErrNotFound):
		return c.JSON(http.StatusNotFound, map[string]string{"error": "payout not found"})
	case errors.Is(err, domain.ErrInvalidTransition):
		return c.JSON(http.StatusConflict, map[string]string{"error": err.Error()})
	default:
		c.Logger().Error(err) // real details go to logs only
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": "internal server error"})
	}
}

func (h *Handler) Upload(c echo.Context) error {
	fh, err := c.FormFile("file")
	if err != nil {
		return respondError(c, fmt.Errorf("%w: multipart field 'file' is required", domain.ErrBadInput))
	}
	f, err := fh.Open()
	if err != nil {
		return respondError(c, err)
	}
	defer f.Close()

	res, err := h.svc.UploadShipments(c.Request().Context(), f)
	if err != nil {
		return respondError(c, err)
	}
	return c.JSON(http.StatusOK, res)
}

func (h *Handler) Calculate(c echo.Context) error {
	items, err := h.svc.CalculatePayouts(c.Request().Context(), c.QueryParam("week"))
	if err != nil {
		return respondError(c, err)
	}
	return c.JSON(http.StatusOK, items)
}

func intParam(c echo.Context, name string, def, max int) int {
	n, err := strconv.Atoi(c.QueryParam(name))
	if err != nil || n < 1 {
		return def
	}
	if n > max {
		return max
	}
	return n
}

func (h *Handler) List(c echo.Context) error {
	page := intParam(c, "page", 1, 1000000)
	size := intParam(c, "page_size", 20, 100)
	items, total, err := h.svc.ListPayouts(c.Request().Context(), c.QueryParam("week"), page, size)
	if err != nil {
		return respondError(c, err)
	}
	return c.JSON(http.StatusOK, map[string]any{
		"data": items, "page": page, "page_size": size, "total": total,
	})
}

func (h *Handler) Approve(c echo.Context) error {
	p, err := h.svc.Approve(c.Request().Context(), c.Param("id"))
	if err != nil {
		return respondError(c, err)
	}
	return c.JSON(http.StatusOK, p)
}

func (h *Handler) Send(c echo.Context) error {
	p, err := h.svc.Send(c.Request().Context(), c.Param("id"), c.Request().Header.Get("Idempotency-Key"))
	if err != nil {
		return respondError(c, err)
	}
	return c.JSON(http.StatusOK, p)
}
