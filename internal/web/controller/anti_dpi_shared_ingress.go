package controller

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/SawaMEN/3x-ui/v3/internal/web/service"
)

func (a *SettingController) sharedIngressPreview(c *gin.Context) {
	var req service.SharedIngressRequest
	if c.Request.Method == http.MethodPost {
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 16<<10)
		if err := c.ShouldBindJSON(&req); err != nil {
			jsonObj(c, nil, err)
			return
		}
	}
	preview, err := service.PreviewSharedIngress(req)
	jsonObj(c, preview, err)
}

func (a *SettingController) sharedIngressValidate(c *gin.Context) {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 16<<10)
	var req service.SharedIngressRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		jsonObj(c, nil, err)
		return
	}
	result, err := service.ValidateSharedIngress(c.Request.Context(), req)
	jsonObj(c, result, err)
}

func (a *SettingController) sharedIngressDraft(c *gin.Context) {
	if c.Request.Method == http.MethodGet {
		draft, err := service.GetSharedIngressDraft()
		jsonObj(c, draft, err)
		return
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 64<<10)
	var draft service.SharedIngressDraft
	if err := c.ShouldBindJSON(&draft); err != nil {
		jsonObj(c, nil, err)
		return
	}
	result, err := service.SaveSharedIngressDraft(draft)
	jsonObj(c, result, err)
}

func (a *SettingController) sharedIngressRuntime(c *gin.Context) {
	status, err := service.SharedIngressRuntimeStatus()
	jsonObj(c, status, err)
}

func (a *SettingController) sharedIngressStart(c *gin.Context) {
	status, err := service.StartSharedIngress(c.Request.Context())
	jsonObj(c, status, err)
}

func (a *SettingController) sharedIngressStop(c *gin.Context) {
	status, err := service.StopSharedIngress()
	jsonObj(c, status, err)
}

func (a *SettingController) sharedIngressInstall(c *gin.Context) {
	status, err := service.InstallSharedIngressHAProxy(c.Request.Context())
	jsonObj(c, status, err)
}

func (a *SettingController) sharedIngressApply(c *gin.Context) {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 128<<10)
	var req service.SharedIngressApplyRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		jsonObj(c, nil, err)
		return
	}
	status, err := service.ApplySharedIngressMigration(c.Request.Context(), req)
	jsonObj(c, status, err)
}

func (a *SettingController) sharedIngressRestore(c *gin.Context) {
	status, err := service.RestoreSharedIngressMigration()
	jsonObj(c, status, err)
}

func (a *SettingController) sharedIngressAutostart(c *gin.Context) {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 1024)
	var req struct {
		Enabled *bool `json:"enabled" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		jsonObj(c, nil, err)
		return
	}
	status, err := service.SetSharedIngressAutostart(c.Request.Context(), *req.Enabled)
	jsonObj(c, status, err)
}
