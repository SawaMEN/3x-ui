package controller

import (
	"errors"

	"github.com/gin-gonic/gin"

	"github.com/SawaMEN/3x-ui/v3/internal/olcrtc"
)

// OlcRTC is a separate WebRTC service, not a sing-box inbound. All endpoints
// inherit the panel's session/token and CSRF middleware.
func NewOlcRTCController(g *gin.RouterGroup) {
	group := g.Group("/olcrtc")
	group.GET("/status", func(c *gin.Context) { jsonObj(c, olcrtc.GetStatus(c.Request.Context()), nil) })
	group.POST("/migration/prepare", func(c *gin.Context) {
		result, err := olcrtc.PrepareMigration(c.Request.Context())
		jsonObj(c, result, err)
	})
	group.GET("/settings", func(c *gin.Context) {
		settings, err := olcrtc.GetSettings()
		jsonObj(c, settings, err)
	})
	group.POST("/settings", func(c *gin.Context) {
		var defaults olcrtc.Defaults
		if err := c.ShouldBindJSON(&defaults); err != nil {
			jsonObj(c, nil, err)
			return
		}
		settings, err := olcrtc.SaveSettings(defaults)
		jsonObj(c, settings, err)
	})
	group.GET("/live", func(c *gin.Context) {
		status, err := olcrtc.Live(c.Request.Context())
		jsonObj(c, status, err)
	})
	group.POST("/migration/activate", func(c *gin.Context) { jsonObj(c, gin.H{"started": true}, olcrtc.Start("migrate")) })
	group.POST("/install", func(c *gin.Context) { jsonObj(c, gin.H{"started": true}, olcrtc.Start("install")) })
	group.POST("/update", func(c *gin.Context) { jsonObj(c, gin.H{"started": true}, olcrtc.Start("update")) })
	group.POST("/remove", func(c *gin.Context) { jsonObj(c, gin.H{"started": true}, olcrtc.Start("remove")) })
	group.POST("/restart", func(c *gin.Context) { jsonObj(c, gin.H{"started": true}, olcrtc.Start("restart")) })
	group.GET("/clients", func(c *gin.Context) {
		clients, err := olcrtc.Clients()
		if err != nil {
			jsonObj(c, nil, err)
			return
		}
		result := make([]gin.H, 0, len(clients))
		for _, client := range clients {
			locations := make([]gin.H, 0, len(client.Locations))
			for _, loc := range client.Locations {
				locations = append(locations, gin.H{
					"name": loc.Name, "carrier": loc.Carrier,
					"endpoint": loc.Endpoint, "transport": loc.Transport, "dns": loc.DNS,
					"options": loc.Options, "link": olcrtc.RoomLink(loc),
				})
			}
			simple := len(client.Locations) == 1 && olcrtc.SimpleLocation(client.Locations[0])
			result = append(result, gin.H{
				"id": client.ID, "enable": !client.Disabled, "quota": client.Quota, "locations": locations,
				"simpleEditable": simple, "link": olcrtc.ClientLink(client),
			})
		}
		jsonObj(c, result, nil)
	})
	group.POST("/clients", func(c *gin.Context) {
		var input olcrtc.ClientInput
		if err := c.ShouldBindJSON(&input); err != nil {
			jsonObj(c, nil, err)
			return
		}
		obj, err := olcrtc.CreateClient(c.Request.Context(), input)
		jsonObj(c, obj, err)
	})
	updateClient := func(c *gin.Context) {
		var input olcrtc.ClientInput
		if err := c.ShouldBindJSON(&input); err != nil {
			jsonObj(c, nil, err)
			return
		}
		obj, err := olcrtc.UpdateClient(c.Request.Context(), c.Param("id"), input)
		jsonObj(c, obj, err)
	}
	group.PUT("/clients/:id", updateClient)
	group.POST("/clients/:id/update", updateClient)
	group.POST("/clients/:id/enable", func(c *gin.Context) {
		var input struct {
			Enable *bool `json:"enable"`
		}
		if err := c.ShouldBindJSON(&input); err != nil || input.Enable == nil {
			jsonObj(c, nil, errors.New("enable must be a boolean"))
			return
		}
		err := olcrtc.SetClientEnabled(c.Request.Context(), c.Param("id"), *input.Enable)
		jsonObj(c, gin.H{"updated": err == nil}, err)
	})
	group.POST("/clients/:id/delete", func(c *gin.Context) {
		err := olcrtc.DeleteClient(c.Request.Context(), c.Param("id"))
		jsonObj(c, gin.H{"removed": err == nil}, err)
	})
	group.POST("/clients/:id/rotate-key", func(c *gin.Context) {
		err := olcrtc.RotateKey(c.Request.Context(), c.Param("id"))
		jsonObj(c, gin.H{"rotated": err == nil}, err)
	})
	// All mutations are native panel operations; no independent admin API.
}
