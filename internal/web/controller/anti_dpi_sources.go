package controller

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/SawaMEN/3x-ui/v3/internal/antidpi"
	"github.com/SawaMEN/3x-ui/v3/internal/web/service"
)

func (a *SettingController) antiDPISourceStatus(c *gin.Context) {
	status, err := service.GetAntiDPIStatus()
	jsonObj(c, status, err)
}

func (a *SettingController) antiDPISourceSettings(c *gin.Context) {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 4096)
	var settings service.AntiDPISourceSettings
	if err := c.ShouldBindJSON(&settings); err != nil {
		jsonObj(c, nil, err)
		return
	}
	if err := service.SaveAntiDPISourceSettings(settings); err != nil {
		jsonObj(c, nil, err)
		return
	}
	// Settings are persisted; runtime errors are reported separately.
	_ = service.ReconcileAntiDPI(c.Request.Context())
	a.antiDPISourceStatus(c)
}

func (a *SettingController) antiDPISourceRefresh(c *gin.Context) {
	err := service.RefreshAntiDPISources(c.Request.Context())
	status, statusErr := service.GetAntiDPIStatus()
	if err != nil {
		jsonObj(c, nil, err)
		return
	}
	jsonObj(c, status, statusErr)
}

func (a *SettingController) antiDPISourceMode(c *gin.Context) {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 4096)
	var req struct {
		Mode string `json:"mode"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		jsonObj(c, nil, err)
		return
	}
	if err := service.SetAntiDPIMode(c.Request.Context(), req.Mode); err != nil {
		jsonObj(c, nil, err)
		return
	}
	a.antiDPISourceStatus(c)
}

func (a *SettingController) antiDPISourcePolicy(c *gin.Context) {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 512<<10)
	var policy antidpi.Policy
	if err := c.ShouldBindJSON(&policy); err != nil {
		jsonObj(c, nil, err)
		return
	}
	if err := service.SaveAntiDPIPolicy(c.Request.Context(), policy); err != nil {
		jsonObj(c, nil, err)
		return
	}
	a.antiDPISourceStatus(c)
}

func (a *SettingController) antiDPISourcePolicyRollback(c *gin.Context) {
	if err := service.RollbackAntiDPIPolicy(c.Request.Context()); err != nil {
		jsonObj(c, nil, err)
		return
	}
	a.antiDPISourceStatus(c)
}

func (a *SettingController) antiDPISourceRollback(c *gin.Context) {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 4096)
	var req struct {
		ID string `json:"id"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		jsonObj(c, nil, err)
		return
	}
	if err := service.RollbackAntiDPISource(c.Request.Context(), req.ID); err != nil {
		jsonObj(c, nil, err)
		return
	}
	a.antiDPISourceStatus(c)
}

func (a *SettingController) antiDPIDomesticBlock(c *gin.Context) {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 64<<10)
	var req struct {
		Enabled            *bool `json:"enabled" binding:"required"`
		ExcludedInboundIDs []int `json:"excludedInboundIds"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		jsonObj(c, nil, err)
		return
	}
	if err := service.SaveAntiDPIDomesticBlock(*req.Enabled, req.ExcludedInboundIDs); err != nil {
		jsonObj(c, nil, err)
		return
	}
	a.antiDPISourceStatus(c)
}
