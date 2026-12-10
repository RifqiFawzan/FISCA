package api

import (
	"github.com/fisca-app/fisca/apps/api/internal/httpx"
	"github.com/fisca-app/fisca/apps/api/internal/service"
	"github.com/gin-gonic/gin"
)

func (h *Handler) listSubscriptions(c *gin.Context) {
	user, ok := h.user(c)
	if !ok {
		return
	}
	q, ok := h.ensureUser(c, user)
	if !ok {
		return
	}
	items, err := h.Svc.ListSubscriptions(c.Request.Context(), q, user)
	if err != nil {
		h.fail(c, err)
		return
	}
	httpx.OK(c, items)
}
func (h *Handler) createSubscription(c *gin.Context) { h.saveSubscription(c, "") }
func (h *Handler) updateSubscription(c *gin.Context) { h.saveSubscription(c, c.Param("id")) }
func (h *Handler) saveSubscription(c *gin.Context, id string) {
	user, ok := h.user(c)
	if !ok {
		return
	}
	var in service.SubscriptionInput
	if !h.bind(c, &in) {
		return
	}
	q, ok := h.ensureUser(c, user)
	if !ok {
		return
	}
	item, err := h.Svc.SaveSubscription(c.Request.Context(), q, user, id, in)
	if err != nil {
		h.fail(c, err)
		return
	}
	if id == "" {
		httpx.Created(c, item)
	} else {
		httpx.OK(c, item)
	}
}
func (h *Handler) deleteSubscription(c *gin.Context) {
	user, ok := h.user(c)
	if !ok {
		return
	}
	q, ok := h.ensureUser(c, user)
	if !ok {
		return
	}
	if err := h.Svc.DeleteSubscription(c.Request.Context(), q, user, c.Param("id")); err != nil {
		h.fail(c, err)
		return
	}
	httpx.OK(c, gin.H{"deleted": true})
}
