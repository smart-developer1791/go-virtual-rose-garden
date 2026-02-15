package main

import (
	"encoding/json"
	"log"
	"math/rand"
	"os"
	"sync"
	"time"

	"github.com/glebarez/sqlite"
	"github.com/gofiber/fiber/v2"
	"github.com/gofiber/template/html/v2"
	"github.com/gofiber/websocket/v2"
	"gorm.io/gorm"
)

type Rose struct {
	ID        uint      `gorm:"primarykey" json:"id"`
	Message   string    `gorm:"not null" json:"message"`
	Author    string    `gorm:"default:'Anonymous'" json:"author"`
	X         float64   `gorm:"not null" json:"x"`
	Z         float64   `gorm:"not null" json:"z"`
	Color     string    `gorm:"default:'#e11d48'" json:"color"`
	Scale     float64   `gorm:"default:1.0" json:"scale"`
	CreatedAt time.Time `gorm:"autoCreateTime" json:"created_at"`
}

type WSMessage struct {
	Type string      `json:"type"`
	Data interface{} `json:"data"`
}

type NewRoseRequest struct {
	Message string  `json:"message"`
	Author  string  `json:"author"`
	X       float64 `json:"x"`
	Z       float64 `json:"z"`
	Color   string  `json:"color"`
}

var (
	db      *gorm.DB
	clients = make(map[*websocket.Conn]bool)
	mutex   = &sync.Mutex{}
)

func main() {
	rand.Seed(time.Now().UnixNano())

	var err error
	db, err = gorm.Open(sqlite.Open("rose_garden.db"), &gorm.Config{})
	if err != nil {
		log.Fatal("Failed to connect database:", err)
	}

	db.AutoMigrate(&Rose{})
	seedInitialRoses()

	engine := html.New("./templates", ".html")
	app := fiber.New(fiber.Config{
		Views: engine,
	})

	// Pages
	app.Get("/", handleIndex)

	// API
	app.Get("/api/roses", handleGetRoses)
	app.Post("/api/roses", handleCreateRose)
	app.Get("/api/stats", handleGetStats)

	// WebSocket
	wsUpgradeMiddleware := func(c *fiber.Ctx) error {
		if websocket.IsWebSocketUpgrade(c) {
			return c.Next()
		}
		return fiber.ErrUpgradeRequired
	}

	app.Use("/rose-ws", wsUpgradeMiddleware)
	app.Get("/rose-ws", websocket.New(handleWebSocket))
	app.Use("/ws", wsUpgradeMiddleware)
	app.Get("/ws", websocket.New(handleWebSocket))

	port := os.Getenv("PORT")
	if port == "" {
		port = "3000"
	}

	log.Printf("Virtual Rose Garden running on http://localhost:%s", port)
	log.Fatal(app.Listen(":" + port))
}

func seedInitialRoses() {
	var count int64
	db.Model(&Rose{}).Count(&count)
	if count == 0 {
		roses := []Rose{
			{Message: "Love is patient, love is kind", Author: "Garden Keeper", X: 0, Z: 0, Color: "#e11d48", Scale: 1.2},
			{Message: "You are my sunshine", Author: "Valentine", X: 2, Z: -1, Color: "#f43f5e", Scale: 1.0},
			{Message: "Forever and always", Author: "Dreamer", X: -1.5, Z: 1.5, Color: "#be123c", Scale: 0.9},
			{Message: "To the moon and back", Author: "Stargazer", X: -2.5, Z: -2, Color: "#fb7185", Scale: 1.1},
			{Message: "My heart belongs to you", Author: "Beloved", X: 1.5, Z: 2, Color: "#9f1239", Scale: 1.0},
		}
		for _, rose := range roses {
			db.Create(&rose)
		}
		log.Println("Seeded initial roses")
	}
}

func handleIndex(c *fiber.Ctx) error {
	return c.Render("index", fiber.Map{})
}

func handleGetRoses(c *fiber.Ctx) error {
	var roses []Rose
	db.Order("created_at asc").Find(&roses)
	return c.JSON(roses)
}

func handleCreateRose(c *fiber.Ctx) error {
	var req NewRoseRequest
	if err := c.BodyParser(&req); err != nil {
		return c.Status(400).JSON(fiber.Map{"error": "Invalid request"})
	}

	if req.Message == "" {
		return c.Status(400).JSON(fiber.Map{"error": "Message is required"})
	}

	if len(req.Message) > 200 {
		req.Message = req.Message[:200]
	}

	if req.Author == "" {
		req.Author = "Anonymous"
	}
	if len(req.Author) > 50 {
		req.Author = req.Author[:50]
	}

	if req.Color == "" {
		colors := []string{"#e11d48", "#f43f5e", "#be123c", "#fb7185", "#9f1239", "#fda4af"}
		req.Color = colors[rand.Intn(len(colors))]
	}

	scale := 0.8 + rand.Float64()*0.4

	rose := Rose{
		Message: req.Message,
		Author:  req.Author,
		X:       req.X,
		Z:       req.Z,
		Color:   req.Color,
		Scale:   scale,
	}

	if err := db.Create(&rose).Error; err != nil {
		return c.Status(500).JSON(fiber.Map{"error": "Failed to plant rose"})
	}

	// Broadcast to all WebSocket clients
	broadcastRose(rose)

	return c.JSON(rose)
}

func handleGetStats(c *fiber.Ctx) error {
	var count int64
	db.Model(&Rose{}).Count(&count)

	var latestRoses []Rose
	db.Order("created_at desc").Limit(5).Find(&latestRoses)

	return c.JSON(fiber.Map{
		"total_roses":  count,
		"latest_roses": latestRoses,
	})
}

func handleWebSocket(c *websocket.Conn) {
	// Register client
	mutex.Lock()
	clients[c] = true
	totalClients := len(clients)
	mutex.Unlock()

	log.Printf("Client connected. Total: %d", totalClients)

	// Send all existing roses on connect
	var roses []Rose
	db.Order("created_at asc").Find(&roses)

	msg := WSMessage{
		Type: "all_roses",
		Data: roses,
	}
	msgBytes, _ := json.Marshal(msg)
	c.WriteMessage(websocket.TextMessage, msgBytes)

	// Keep connection alive and handle messages
	for {
		_, message, err := c.ReadMessage()
		if err != nil {
			break
		}

		// Handle ping/pong or other client messages
		var clientMsg map[string]interface{}
		if json.Unmarshal(message, &clientMsg) == nil {
			if clientMsg["type"] == "ping" {
				pong := WSMessage{Type: "pong", Data: nil}
				pongBytes, _ := json.Marshal(pong)
				c.WriteMessage(websocket.TextMessage, pongBytes)
			}
		}
	}

	// Unregister client
	mutex.Lock()
	delete(clients, c)
	totalClients = len(clients)
	mutex.Unlock()

	log.Printf("Client disconnected. Total: %d", totalClients)
}

func broadcastRose(rose Rose) {
	msg := WSMessage{
		Type: "new_rose",
		Data: rose,
	}
	msgBytes, _ := json.Marshal(msg)

	mutex.Lock()
	defer mutex.Unlock()

	for client := range clients {
		err := client.WriteMessage(websocket.TextMessage, msgBytes)
		if err != nil {
			client.Close()
			delete(clients, client)
		}
	}
}
