package handler

import (
	"encoding/json"
	"log"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"github.com/gorilla/websocket"
	"github.com/klados/api/internal/middleware"
	"github.com/klados/api/internal/model"
	"gorm.io/gorm"
)

// wsSubprotocol はブラウザが認証トークンを Sec-WebSocket-Protocol で渡すときの目印。
// クライアントは new WebSocket(url, ["klados", token]) で接続する。
// クエリ文字列に載せるとアクセスログにトークンが残るため使わない。
const wsSubprotocol = "klados"

// wsMaxMessageBytes はページ全文を送る doc_change を受け付けられる大きさ（JSON API の上限と同じ）
const wsMaxMessageBytes = 2 * 1024 * 1024

// wsRelayTypes はクライアントから他の編集者へ中継してよいメッセージ種別
var wsRelayTypes = map[string]bool{
	"edit":                true,
	"doc_change":          true,
	"content_update":      true,
	"presence":            true,
	"collaborator_joined": true,
	"cursor":              true,
	"join":                true,
}

type WSMessage struct {
	Type      string          `json:"type"` // "join", "leave", "edit", "cursor", "ping", "pong"
	PageID    string          `json:"page_id,omitempty"`
	UserID    string          `json:"user_id,omitempty"`
	UserName  string          `json:"user_name,omitempty"`
	Content   string          `json:"content,omitempty"`
	Cursor    interface{}     `json:"cursor,omitempty"`
	Version   int             `json:"version,omitempty"`
	Data      json.RawMessage `json:"data,omitempty"`
	Timestamp int64           `json:"timestamp,omitempty"`
	Count     int             `json:"count,omitempty"`
	// SenderID と User はブラウザ側の共同編集 UI が使う（タブ単位の ID と表示用プロフィール）
	SenderID string          `json:"sender_id,omitempty"`
	User     json.RawMessage `json:"user,omitempty"`
}

type WSClient struct {
	Hub       *WSHub
	Conn      *websocket.Conn
	Send      chan []byte
	PageID    string
	UserID    string
	UserName  string
	closeOnce sync.Once
}

func (c *WSClient) CloseSend() {
	c.closeOnce.Do(func() {
		close(c.Send)
	})
}

func (c *WSClient) SafeSend(msg []byte) (sent bool) {
	defer func() {
		if r := recover(); r != nil {
			sent = false
		}
	}()
	select {
	case c.Send <- msg:
		return true
	default:
		return false
	}
}

type wsRoomMessage struct {
	pageID        string
	sender        *WSClient
	message       []byte
	excludeSender bool
}

type WSHub struct {
	rooms      map[string]map[*WSClient]bool
	register   chan *WSClient
	unregister chan *WSClient
	broadcast  chan wsRoomMessage
	mu         sync.RWMutex
}

func NewWSHub() *WSHub {
	return &WSHub{
		rooms:      make(map[string]map[*WSClient]bool),
		register:   make(chan *WSClient),
		unregister: make(chan *WSClient),
		broadcast:  make(chan wsRoomMessage, 256),
	}
}

func (h *WSHub) Run() {
	defer func() {
		if r := recover(); r != nil {
			log.Printf("recovered panic in WSHub: %v", r)
			go h.Run()
		}
	}()

	for {
		select {
		case client := <-h.register:
			h.mu.Lock()
			if _, ok := h.rooms[client.PageID]; !ok {
				h.rooms[client.PageID] = make(map[*WSClient]bool)
			}
			h.rooms[client.PageID][client] = true
			count := len(h.rooms[client.PageID])
			h.mu.Unlock()

			// Broadcast user join event to everyone in the room
			joinMsg, _ := json.Marshal(WSMessage{
				Type:      "join",
				PageID:    client.PageID,
				UserID:    client.UserID,
				UserName:  client.UserName,
				Timestamp: time.Now().UnixMilli(),
				Count:     count,
			})
			h.broadcastMessage(client.PageID, client, joinMsg, false)

		case client := <-h.unregister:
			h.mu.Lock()
			if clients, ok := h.rooms[client.PageID]; ok {
				if _, exists := clients[client]; exists {
					delete(clients, client)
					client.CloseSend()
					count := len(clients)
					if count == 0 {
						delete(h.rooms, client.PageID)
					}
					h.mu.Unlock()

					// Broadcast user leave event to remaining clients in the room
					leaveMsg, _ := json.Marshal(WSMessage{
						Type:      "leave",
						PageID:    client.PageID,
						UserID:    client.UserID,
						UserName:  client.UserName,
						Timestamp: time.Now().UnixMilli(),
						Count:     count,
					})
					h.broadcastMessage(client.PageID, nil, leaveMsg, false)
					continue
				}
			}
			h.mu.Unlock()

		case msg := <-h.broadcast:
			h.broadcastMessage(msg.pageID, msg.sender, msg.message, msg.excludeSender)
		}
	}
}

func (h *WSHub) broadcastMessage(pageID string, sender *WSClient, msg []byte, excludeSender bool) {
	h.mu.RLock()
	clients, ok := h.rooms[pageID]
	if !ok {
		h.mu.RUnlock()
		return
	}
	// Copy slice of clients to avoid holding lock during send
	clientList := make([]*WSClient, 0, len(clients))
	for c := range clients {
		if excludeSender && c == sender {
			continue
		}
		clientList = append(clientList, c)
	}
	h.mu.RUnlock()

	for _, client := range clientList {
		if !client.SafeSend(msg) {
			h.mu.Lock()
			if clients, ok := h.rooms[pageID]; ok {
				delete(clients, client)
			}
			client.CloseSend()
			h.mu.Unlock()
		}
	}
}

func (h *WSHub) GetRoomClientCount(pageID string) int {
	h.mu.RLock()
	defer h.mu.RUnlock()
	if clients, ok := h.rooms[pageID]; ok {
		return len(clients)
	}
	return 0
}

func (h *WSHub) BroadcastToRoom(pageID string, msg WSMessage) {
	data, err := json.Marshal(msg)
	if err == nil {
		h.broadcast <- wsRoomMessage{
			pageID:        pageID,
			sender:        nil,
			message:       data,
			excludeSender: false,
		}
	}
}

func (c *WSClient) ReadPump() {
	defer func() {
		c.Hub.unregister <- c
		c.Conn.Close()
	}()

	c.Conn.SetReadLimit(wsMaxMessageBytes)
	_ = c.Conn.SetReadDeadline(time.Now().Add(60 * time.Second))
	c.Conn.SetPongHandler(func(string) error {
		_ = c.Conn.SetReadDeadline(time.Now().Add(60 * time.Second))
		return nil
	})

	for {
		_, message, err := c.Conn.ReadMessage()
		if err != nil {
			if websocket.IsUnexpectedCloseError(err, websocket.CloseGoingAway, websocket.CloseAbnormalClosure) {
				log.Printf("websocket read error: %v", err)
			}
			break
		}

		var wsMsg WSMessage
		if err := json.Unmarshal(message, &wsMsg); err != nil {
			continue
		}
		if wsMsg.Type == "ping" {
			if pong, err := json.Marshal(WSMessage{Type: "pong", Timestamp: time.Now().UnixMilli()}); err == nil {
				c.SafeSend(pong)
			}
			continue
		}
		if !wsRelayTypes[wsMsg.Type] {
			continue
		}

		// 部屋と送信者の身元はサーバー側の認証結果で上書きする（なりすまし防止）
		wsMsg.PageID = c.PageID
		wsMsg.UserID = c.UserID
		wsMsg.UserName = c.UserName
		if wsMsg.Timestamp == 0 {
			wsMsg.Timestamp = time.Now().UnixMilli()
		}

		encoded, err := json.Marshal(wsMsg)
		if err != nil {
			continue
		}

		// Broadcast edits and cursor movements to other clients on the same page
		c.Hub.broadcast <- wsRoomMessage{
			pageID:        c.PageID,
			sender:        c,
			message:       encoded,
			excludeSender: true,
		}
	}
}

func (c *WSClient) WritePump() {
	ticker := time.NewTicker(30 * time.Second)
	defer func() {
		ticker.Stop()
		c.Conn.Close()
	}()

	for {
		select {
		case message, ok := <-c.Send:
			_ = c.Conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
			if !ok {
				_ = c.Conn.WriteMessage(websocket.CloseMessage, []byte{})
				return
			}

			w, err := c.Conn.NextWriter(websocket.TextMessage)
			if err != nil {
				return
			}
			if _, err := w.Write(message); err != nil {
				return
			}
			if err := w.Close(); err != nil {
				return
			}

		case <-ticker.C:
			_ = c.Conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
			if err := c.Conn.WriteMessage(websocket.PingMessage, nil); err != nil {
				return
			}
		}
	}
}

type WSHandler struct {
	Hub       *WSHub
	DB        *gorm.DB
	JWTSecret string
	// AllowOrigin は CORS と同じ基準でブラウザの接続元を検証する（nil なら同一ホストのみ許可）
	AllowOrigin func(origin string) bool

	upgrader websocket.Upgrader
}

func NewWSHandler(hub *WSHub, db *gorm.DB, jwtSecret string, allowOrigin func(string) bool) *WSHandler {
	h := &WSHandler{Hub: hub, DB: db, JWTSecret: jwtSecret, AllowOrigin: allowOrigin}
	h.upgrader = websocket.Upgrader{
		ReadBufferSize:  1024,
		WriteBufferSize: 1024,
		Subprotocols:    []string{wsSubprotocol},
		CheckOrigin:     h.checkOrigin,
	}
	return h
}

// checkOrigin はクロスサイト WebSocket ハイジャック（Cookie 認証の悪用）を防ぐ
func (h *WSHandler) checkOrigin(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true // ブラウザ以外のクライアント
	}
	if u, err := url.Parse(origin); err == nil && strings.EqualFold(u.Host, r.Host) {
		return true
	}
	return h.AllowOrigin != nil && h.AllowOrigin(origin)
}

// wsToken は Sec-WebSocket-Protocol / Authorization / ログイン Cookie の順で認証トークンを取り出す
func wsToken(c *gin.Context) string {
	for _, header := range c.Request.Header.Values("Sec-WebSocket-Protocol") {
		parts := strings.Split(header, ",")
		hasMarker := false
		token := ""
		for _, p := range parts {
			p = strings.TrimSpace(p)
			if p == wsSubprotocol {
				hasMarker = true
			} else if p != "" {
				token = p
			}
		}
		if hasMarker && token != "" {
			return token
		}
	}
	return middleware.ExtractToken(c)
}

// authenticate はトークンを検証してユーザーを返す
func (h *WSHandler) authenticate(c *gin.Context) (*model.User, bool) {
	raw := wsToken(c)
	if raw == "" || h.JWTSecret == "" || h.DB == nil {
		return nil, false
	}
	claims := jwt.MapClaims{}
	t, err := jwt.ParseWithClaims(raw, claims, func(*jwt.Token) (interface{}, error) {
		return []byte(h.JWTSecret), nil
	}, jwt.WithValidMethods([]string{"HS256"}))
	if err != nil || !t.Valid {
		return nil, false
	}
	sub, _ := claims["sub"].(string)
	uid, err := uuid.Parse(sub)
	if err != nil {
		return nil, false
	}
	var user model.User
	if err := h.DB.Where("id = ?", uid).First(&user).Error; err != nil {
		return nil, false
	}
	return &user, true
}

// HandlePageWS は共同編集用の WebSocket。以前は認証がなく、誰でも任意ページの部屋に参加して
// 編集中のエディタへ本文（doc_change）を送り込めたため、ページ編集権限を持つユーザーに限定する。
func (h *WSHandler) HandlePageWS(c *gin.Context) {
	pageID := c.Param("id")
	if _, err := uuid.Parse(pageID); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid page id"})
		return
	}

	user, ok := h.authenticate(c)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "authentication required"})
		return
	}
	c.Set("user_id", user.ID.String())
	if _, _, ok := requirePagePerm(c, h.DB, pageID, PermEditPages, false); !ok {
		return
	}

	userName := strings.TrimSpace(user.DisplayName)
	if userName == "" {
		userName = user.Username
	}

	conn, err := h.upgrader.Upgrade(c.Writer, c.Request, nil)
	if err != nil {
		log.Printf("failed to upgrade websocket: %v", err)
		return
	}

	client := &WSClient{
		Hub:      h.Hub,
		Conn:     conn,
		Send:     make(chan []byte, 256),
		PageID:   pageID,
		UserID:   user.ID.String(),
		UserName: userName,
	}

	h.Hub.register <- client

	go client.WritePump()
	go client.ReadPump()
}
