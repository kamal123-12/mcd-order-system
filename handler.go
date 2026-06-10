package main

import (
	"encoding/json"
	"fmt"
	"net/http"
)

// CORS ミドルウェア
func CORS(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Methods", "POST, GET, PUT, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type")

		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusOK)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// JSON 返却共通ユーティリティ
func respondJSON(w http.ResponseWriter, status int, data interface{}) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	resBytes, _ := json.Marshal(data)
	logger.Printf("[API OUT] Status: %d, Response: %s", status, string(resBytes))
	w.Write(resBytes)
}

// エラー応答用ユーティリティ
func respondError(w http.ResponseWriter, status int, message string) {
	respondJSON(w, status, map[string]string{"result": "NG", "message": message})
}

// ----------------------------------------------------------------------------
// 3.1 注文管理機能ハンドラ
// ----------------------------------------------------------------------------

type PostOrderRequest struct {
	MessageType string      `json:"messageType"`
	TerminalNo  string      `json:"terminalNo"`
	TotalAmount int         `json:"totalAmount"`
	Items       []OrderItem `json:"items"`
}

func HandlePostOrders(w http.ResponseWriter, r *http.Request) {
	var req PostOrderRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondError(w, http.StatusBadRequest, "Invalid JSON format")
		return
	}
	reqBytes, _ := json.Marshal(req)
	logger.Printf("[API IN] POST /api/orders, Body: %s", string(reqBytes))

	// 入力チェックバリデーション
	if req.TerminalNo == "" {
		respondError(w, http.StatusBadRequest, "terminalNo is required")
		return
	}
	if req.MessageType != "ORDER_CONFIRM" {
		respondError(w, http.StatusBadRequest, "Invalid messageType. Must be 'ORDER_CONFIRM'")
		return
	}
	if req.TotalAmount < 1 {
		respondError(w, http.StatusBadRequest, "totalAmount must be >= 1")
		return
	}
	if len(req.Items) < 1 || len(req.Items) > 5 {
		respondError(w, http.StatusBadRequest, "items count must be between 1 and 5")
		return
	}

	calcTotal := 0
	menuSet := make(map[string]bool)

	for _, item := range req.Items {
		if item.MenuName == "" {
			respondError(w, http.StatusBadRequest, "menuName is required for all items")
			return
		}
		if item.UnitPrice < 1 {
			respondError(w, http.StatusBadRequest, "unitPrice must be >= 1")
			return
		}
		if item.Quantity < 1 || item.Quantity > 5 {
			respondError(w, http.StatusBadRequest, "quantity must be between 1 and 5")
			return
		}
		if menuSet[item.MenuName] {
			respondError(w, http.StatusBadRequest, fmt.Sprintf("Duplicate menuName found: %s", item.MenuName))
			return
		}
		menuSet[item.MenuName] = true
		calcTotal += item.UnitPrice * item.Quantity
	}

	if calcTotal != req.TotalAmount {
		respondError(w, http.StatusBadRequest, fmt.Sprintf("totalAmount mismatch. Expected: %d, Calculated: %d", req.TotalAmount, calcTotal))
		return
	}

	// DB登録処理（Tx内）
	orderNo, err := InsertOrderTx(req.TerminalNo, req.Items)
	if err != nil {
		logger.Printf("[DB ERROR] Insert failed: %v", err)
		respondError(w, http.StatusInternalServerError, "Database error occurred")
		return
	}

	logger.Printf("[DB INSERT] Successfully registered order. OrderNo: %s", orderNo)

	respondJSON(w, http.StatusOK, map[string]interface{}{
		"result":      "OK",
		"orderNo":     orderNo,
		"orderStatus": StatusReceived,
		"totalAmount": req.TotalAmount,
		"message":     "Order successfully placed.",
	})
}

func HandleGetOrders(w http.ResponseWriter, r *http.Request) {
	logger.Printf("[API IN] GET /api/orders, Query: %s", r.URL.RawQuery)
	statusFilter := r.URL.Query().Get("status")

	summaries, err := GetOrderSummaries(statusFilter)
	if err != nil {
		logger.Printf("[DB ERROR] Select summaries failed: %v", err)
		respondError(w, http.StatusInternalServerError, "Database error")
		return
	}

	respondJSON(w, http.StatusOK, summaries)
}

func HandleGetOrderDetails(w http.ResponseWriter, r *http.Request) {
	orderNo := r.PathValue("orderNo")
	logger.Printf("[API IN] GET /api/orders/%s", orderNo)

	if orderNo == "" {
		respondError(w, http.StatusBadRequest, "orderNo path parameter is required")
		return
	}

	items, err := GetOrderDetails(orderNo)
	if err != nil {
		logger.Printf("[DB ERROR] Select details failed: %v", err)
		respondError(w, http.StatusInternalServerError, "Database error")
		return
	}

	if len(items) == 0 {
		respondError(w, http.StatusNotFound, "Order not found")
		return
	}

	respondJSON(w, http.StatusOK, items)
}

type PutStatusRequest struct {
	OrderStatus string `json:"orderStatus"`
}

func HandlePutOrderStatus(w http.ResponseWriter, r *http.Request) {
	orderNo := r.PathValue("orderNo")
	var req PutStatusRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondError(w, http.StatusBadRequest, "Invalid JSON")
		return
	}
	reqBytes, _ := json.Marshal(req)
	logger.Printf("[API IN] PUT /api/orders/%s/status, Body: %s", orderNo, string(reqBytes))

	if req.OrderStatus != StatusReceived && req.OrderStatus != StatusCooking && req.OrderStatus != StatusDelivered {
		respondError(w, http.StatusBadRequest, "Invalid orderStatus value")
		return
	}

	affected, err := UpdateOrderStatus(orderNo, req.OrderStatus)
	if err != nil {
		logger.Printf("[DB ERROR] Status update failed: %v", err)
		respondError(w, http.StatusInternalServerError, "Database error")
		return
	}

	if affected == 0 {
		respondError(w, http.StatusNotFound, "Target order not found")
		return
	}

	logger.Printf("[DB UPDATE] OrderNo %s updated to status: %s", orderNo, req.OrderStatus)
	respondJSON(w, http.StatusOK, map[string]string{"result": "OK"})
}

// ----------------------------------------------------------------------------
// 3.2 フロント掲示板機能ハンドラ
// ----------------------------------------------------------------------------

type BoardRequest struct {
	TerminalNo  string `json:"terminalNo"`
	MessageType string `json:"messageType"`
	OrderNo     string `json:"orderNo,omitempty"`
}

func HandlePostBoard(w http.ResponseWriter, r *http.Request) {
	var req BoardRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondError(w, http.StatusBadRequest, "Invalid JSON")
		return
	}
	reqBytes, _ := json.Marshal(req)
	logger.Printf("[API IN] POST /api/board, Body: %s", string(reqBytes))

	if req.MessageType != "BOARD_REQUEST" {
		respondError(w, http.StatusBadRequest, "Invalid messageType. Must be 'BOARD_REQUEST'")
		return
	}

	// orderNo 指定時は「受け渡し済み」に更新
	if req.OrderNo != "" {
		affected, err := UpdateOrderStatus(req.OrderNo, StatusDelivered)
		if err != nil {
			logger.Printf("[DB ERROR] Board status update failed: %v", err)
			respondError(w, http.StatusInternalServerError, "Database error")
			return
		}
		if affected > 0 {
			logger.Printf("[DB UPDATE][BOARD] OrderNo %s updated to '受け渡し済み'", req.OrderNo)
		}
	}

	// 掲示板用最新情報取得
	cookingOrders, readyOrders, err := GetBoardOrders()
	if err != nil {
		logger.Printf("[DB ERROR] Fetch board data failed: %v", err)
		respondError(w, http.StatusInternalServerError, "Database error")
		return
	}

	// スライスが空の時のJSON表現を [] に統一
	if cookingOrders == nil {
		cookingOrders = []string{}
	}
	if readyOrders == nil {
		readyOrders = []string{}
	}

	respondJSON(w, http.StatusOK, map[string]interface{}{
		"result":        "OK",
		"cookingOrders": cookingOrders,
		"readyOrders":   readyOrders,
	})
}

// ----------------------------------------------------------------------------
// 3.3 厨房機能ハンドラ
// ----------------------------------------------------------------------------

type KitchenRequest struct {
	TerminalNo  string `json:"terminalNo,omitempty"`
	MessageType string `json:"messageType"`
	OrderNo     string `json:"orderNo,omitempty"`
}

func HandlePostKitchen(w http.ResponseWriter, r *http.Request) {
	var req KitchenRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondError(w, http.StatusBadRequest, "Invalid JSON")
		return
	}
	reqBytes, _ := json.Marshal(req)
	logger.Printf("[API IN] POST /api/kitchen, Body: %s", string(reqBytes))

	if req.MessageType != "KITCHEN_REQUEST" {
		respondError(w, http.StatusBadRequest, "Invalid messageType. Must be 'KITCHEN_REQUEST'")
		return
	}

	// orderNo 指定時は「調理済み」に更新
	if req.OrderNo != "" {
		affected, err := UpdateOrderStatus(req.OrderNo, StatusCooking)
		if err != nil {
			logger.Printf("[DB ERROR] Kitchen status update failed: %v", err)
			respondError(w, http.StatusInternalServerError, "Database error")
			return
		}
		if affected > 0 {
			logger.Printf("[DB UPDATE][KITCHEN] OrderNo %s updated to '調理済み'", req.OrderNo)
		}
	}

	// 厨房用（未調理オーダ）の最新情報取得
	orders, err := GetKitchenOrders()
	if err != nil {
		logger.Printf("[DB ERROR] Fetch kitchen data failed: %v", err)
		respondError(w, http.StatusInternalServerError, "Database error")
		return
	}

	respondJSON(w, http.StatusOK, map[string]interface{}{
		"result": "OK",
		"orders": orders,
	})
}