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
