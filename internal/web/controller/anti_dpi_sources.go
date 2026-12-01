package controller

import (
	"net/http"

	"github.com/gin-gonic/gin"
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
