package api

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/fisca-app/fisca/apps/api/internal/httpx"
	"github.com/fisca-app/fisca/apps/api/internal/infrastructure/database/generated"
	"github.com/fisca-app/fisca/apps/api/internal/service"
)

const endpointPayInvoice = "POST /invoices/pay"

func (h *Handler) listInvoices(c *gin.Context) {
	userID, ok := h.user(c)
	if !ok {
		return
	}
	q, ok := h.ensureUser(c, userID)
	if !ok {
		return
	}
	items, err := h.Svc.ListInvoices(c.Request.Context(), q, userID, service.ListInvoicesInput{
		Direction: c.Query("direction"),
		Status:    c.Query("status"),
		Q:         c.Query("q"),
		Limit:     queryInt(c, "limit", 50),
	})
	if err != nil {
		h.fail(c, err)
		return
	}
	httpx.OK(c, items)
}

func (h *Handler) createInvoice(c *gin.Context) {
	userID, ok := h.user(c)
	if !ok {
		return
	}
	var in service.CreateInvoiceInput
	if !h.bind(c, &in) {
		return
	}
	if _, ok := h.ensureUser(c, userID); !ok {
		return
	}

	ctx := c.Request.Context()
	var created service.InvoiceDTO
	err := h.Svc.WithTx(ctx, func(q *generated.Queries) error {
		inv, err := h.Svc.CreateInvoice(ctx, q, userID, in, h.writeContext(c))
		if err != nil {
			return err
		}
		created = inv
		return nil
	})
	if err != nil {
		h.fail(c, err)
		return
	}
	httpx.Created(c, created)
}

func (h *Handler) getInvoice(c *gin.Context) {
	userID, ok := h.user(c)
	if !ok {
		return
	}
	q, ok := h.ensureUser(c, userID)
	if !ok {
		return
	}
	inv, err := h.Svc.GetInvoice(c.Request.Context(), q, userID, c.Param("id"))
	if err != nil {
		h.fail(c, err)
		return
	}
	httpx.OK(c, inv)
}

func (h *Handler) updateInvoice(c *gin.Context) {
	userID, ok := h.user(c)
	if !ok {
		return
	}
	var in service.UpdateInvoiceInput
	if !h.bind(c, &in) {
		return
	}
	if _, ok := h.ensureUser(c, userID); !ok {
		return
	}

	ctx := c.Request.Context()
	var updated service.InvoiceDTO
	err := h.Svc.WithTx(ctx, func(q *generated.Queries) error {
		inv, err := h.Svc.UpdateInvoice(ctx, q, userID, c.Param("id"), in, h.writeContext(c))
		if err != nil {
			return err
		}
		updated = inv
		return nil
	})
	if err != nil {
		h.fail(c, err)
		return
	}
	httpx.OK(c, updated)
}

func (h *Handler) payInvoice(c *gin.Context) {
	userID, ok := h.user(c)
	if !ok {
		return
	}
	var in service.PayInvoiceInput
	if c.Request.ContentLength > 0 {
		if !h.bind(c, &in) {
			return
		}
	}
	key, ok := h.idempotencyKey(c, true)
	if !ok {
		return
	}
	if _, ok := h.ensureUser(c, userID); !ok {
		return
	}

	ctx := c.Request.Context()
	payload := struct {
		ID    string                  `json:"id"`
		Input service.PayInvoiceInput `json:"input"`
	}{ID: c.Param("id"), Input: in}

	replay, done, err := h.Svc.BeginIdempotency(ctx, h.Svc.Q, userID, key, endpointPayInvoice, payload)
	if err != nil {
		h.fail(c, err)
		return
	}
	if done {
		replayResponse(c, replay)
		return
	}

	var out service.PayInvoiceResult
	err = h.Svc.WithTx(ctx, func(q *generated.Queries) error {
		res, err := h.Svc.PayInvoice(ctx, q, userID, payload.ID, payload.Input, h.writeContext(c))
		if err != nil {
			return err
		}
		out = res
		envelope := httpx.Envelope{
			Data: out,
			Meta: &httpx.Meta{RequestID: httpx.RequestID(c)},
		}
		return h.Svc.CompleteIdempotency(ctx, q, userID, key, endpointPayInvoice, http.StatusOK, envelope)
	})
	if err != nil {
		h.Svc.AbortIdempotency(ctx, h.Svc.Q, userID, key, endpointPayInvoice)
		h.fail(c, err)
		return
	}
	httpx.OK(c, out)
}

func (h *Handler) archiveInvoice(c *gin.Context) {
	userID, ok := h.user(c)
	if !ok {
		return
	}
	if _, ok := h.ensureUser(c, userID); !ok {
		return
	}

	ctx := c.Request.Context()
	err := h.Svc.WithTx(ctx, func(q *generated.Queries) error {
		return h.Svc.ArchiveInvoice(ctx, q, userID, c.Param("id"), h.writeContext(c))
	})
	if err != nil {
		h.fail(c, err)
		return
	}
	httpx.OK(c, gin.H{"archived": true})
}
