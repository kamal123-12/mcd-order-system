package main

import (
	"database/sql"
	"fmt"
	"strings"
	"time"

	_ "github.com/mattn/go-sqlite3"
)

var db *sql.DB

// DB接続用定数
const (
	StatusReceived  = "オーダ受信済み"
	StatusCooking   = "調理済み"
	StatusDelivered = "受け渡し済み"
)

// InitDB はデータベースの接続および初期スキーマ定義を行います
func InitDB() error {
	var err error
	// 同時書き込み対策のタイムアウト設定を付与
	db, err = sql.Open("sqlite3", "order.db?_busy_timeout=5000")
	if err != nil {
		return err
	}

	// 同時書き込み対策として接続数を1に制限
	db.SetMaxOpenConns(1)

	if err := db.Ping(); err != nil {
		return err
	}

	// テーブル作成クエリの実行
	query := `
	CREATE TABLE IF NOT EXISTS order_items (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		order_no TEXT NOT NULL,
		terminal_no TEXT NOT NULL,
		order_status TEXT NOT NULL,
		item_no INTEGER NOT NULL,
		menu_name TEXT NOT NULL,
		unit_price INTEGER NOT NULL,
		quantity INTEGER NOT NULL,
		subtotal INTEGER NOT NULL,
		created_at DATETIME DEFAULT CURRENT_TIMESTAMP
	);`

	_, err = db.Exec(query)
	return err
}

// CloseDB はDB接続を閉じます
func CloseDB() {
	if db != nil {
		db.Close()
	}
}

// Struct 定義
type OrderItem struct {
	ID         int       `json:"id,omitempty"`
	OrderNo    string    `json:"orderNo"`
	TerminalNo string    `json:"terminalNo,omitempty"`
	Status     string    `json:"orderStatus,omitempty"`
	ItemNo     int       `json:"itemNo,omitempty"`
	MenuName   string    `json:"menuName"`
	UnitPrice  int       `json:"unitPrice,omitempty"`
	Quantity   int       `json:"quantity"`
	Subtotal   int       `json:"subtotal,omitempty"`
	CreatedAt  time.Time `json:"createdAt,omitempty"`
}

type OrderSummary struct {
	OrderNo     string      `json:"orderNo"`
	TerminalNo  string      `json:"terminalNo"`
	OrderStatus string      `json:"orderStatus"`
	TotalAmount int         `json:"totalAmount"`
	Items       []OrderItem `json:"items,omitempty"`
}

// InsertOrderTx は同一トランザクション内で採番からインサートまで厳格に処理します
func InsertOrderTx(terminalNo string, items []OrderItem) (string, error) {
	tx, err := db.Begin()
	if err != nil {
		return "", err
	}
	defer tx.Rollback()

	now := time.Now()
	datePrefix := now.Format("0102") // MMDD形式

	// 本日の最大連番を取得 (排他制御：MaxOpenConns(1) と同一Tx内処理による)
	var lastOrderNo sql.NullString
	querySelect := `SELECT order_no FROM order_items WHERE order_no LIKE ? ORDER BY id DESC LIMIT 1`
	err = tx.QueryRow(querySelect, datePrefix+"-%").Scan(&lastOrderNo)

	nextSeq := 1
	if err == nil && lastOrderNo.Valid {
		parts := strings.Split(lastOrderNo.String, "-")
		if len(parts) == 2 {
			var seq int
			_, fmtErr := fmt.Sscanf(parts[1], "%03d", &seq)
			if fmtErr == nil {
				nextSeq = seq + 1
			}
		}
	} else if err != nil && err != sql.ErrNoRows {
		return "", err
	}

	orderNo := fmt.Sprintf("%s-%03d", datePrefix, nextSeq)

	// 明細のINSERT
	queryInsert := `
	INSERT INTO order_items (order_no, terminal_no, order_status, item_no, menu_name, unit_price, quantity, subtotal)
	VALUES (?, ?, ?, ?, ?, ?, ?, ?)`

	for i, item := range items {
		itemNo := i + 1
		subtotal := item.UnitPrice * item.Quantity
		_, err := tx.Exec(queryInsert, orderNo, terminalNo, StatusReceived, itemNo, item.MenuName, item.UnitPrice, item.Quantity, subtotal)
		if err != nil {
			return "", err
		}
	}

	if err := tx.Commit(); err != nil {
		return "", err
	}

	return orderNo, nil
}

// GetOrderSummaries は注文一覧またはステータス指定の一覧をサマリーとして取得します
func GetOrderSummaries(statusFilter string) ([]OrderSummary, error) {
	var query string
	var args []interface{}

	if statusFilter != "" {
		query = `SELECT order_no, terminal_no, order_status, subtotal FROM order_items WHERE order_status = ? ORDER BY id ASC`
		args = append(args, statusFilter)
	} else {
		query = `SELECT order_no, terminal_no, order_status, subtotal FROM order_items ORDER BY id ASC`
	}

	rows, err := db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	summaryMap := make(map[string]*OrderSummary)
	var orderList []string // 順序維持用

	for rows.Next() {
		var oNo, tNo, oStatus string
		var subtotal int
		if err := rows.Scan(&oNo, &tNo, &oStatus, &subtotal); err != nil {
			return nil, err
		}

		if _, exists := summaryMap[oNo]; !exists {
			summaryMap[oNo] = &OrderSummary{
				OrderNo:     oNo,
				TerminalNo:  tNo,
				OrderStatus: oStatus,
				TotalAmount: 0,
			}
			orderList = append(orderList, oNo)
		}
		summaryMap[oNo].TotalAmount += subtotal
	}

	result := []OrderSummary{}
	for _, oNo := range orderList {
		result = append(result, *summaryMap[oNo])
	}

	return result, nil
}

// GetOrderDetails は特定の注文番号に紐づくすべての明細を取得します
func GetOrderDetails(orderNo string) ([]OrderItem, error) {
	query := `SELECT id, order_no, terminal_no, order_status, item_no, menu_name, unit_price, quantity, subtotal, created_at 
	          FROM order_items WHERE order_no = ? ORDER BY item_no ASC`

	rows, err := db.Query(query, orderNo)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var items []OrderItem
	for rows.Next() {
		var item OrderItem
		err := rows.Scan(&item.ID, &item.OrderNo, &item.TerminalNo, &item.Status, &item.ItemNo, &item.MenuName, &item.UnitPrice, &item.Quantity, &item.Subtotal, &item.CreatedAt)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}

	return items, nil
}

// UpdateOrderStatus はステータスのみを更新します
func UpdateOrderStatus(orderNo string, nextStatus string) (int64, error) {
	query := `UPDATE order_items SET order_status = ? WHERE order_no = ?`
	res, err := db.Exec(query, nextStatus, orderNo)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// GetBoardOrders は掲示板用のステータス別注文番号リストを取得します
func GetBoardOrders() ([]string, []string, error) {
	query := `SELECT order_no, order_status FROM order_items GROUP BY order_no`
	rows, err := db.Query(query)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()

	var cookingOrders []string
	var readyOrders []string

	for rows.Next() {
		var oNo, status string
		if err := rows.Scan(&oNo, &status); err != nil {
			return nil, nil, err
		}
		if status == StatusReceived {
			cookingOrders = append(cookingOrders, oNo)
		} else if status == StatusCooking {
			readyOrders = append(readyOrders, oNo)
		}
	}
	return cookingOrders, readyOrders, nil
}

// KitchenOrder は厨房用サマリー構造体
type KitchenOrder struct {
	OrderNo string      `json:"orderNo"`
	Items   []OrderItem `json:"items"`
}

// GetKitchenOrders は「オーダ受信済み」の全注文と明細を取得します
func GetKitchenOrders() ([]KitchenOrder, error) {
	query := `SELECT order_no, menu_name, quantity FROM order_items WHERE order_status = ? ORDER BY id ASC`
	rows, err := db.Query(query, StatusReceived)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	kitchenMap := make(map[string]*KitchenOrder)
	var orderList []string

	for rows.Next() {
		var oNo, menuName string
		var qty int
		if err := rows.Scan(&oNo, &menuName, &qty); err != nil {
			return nil, err
		}

		if _, exists := kitchenMap[oNo]; !exists {
			kitchenMap[oNo] = &KitchenOrder{
				OrderNo: oNo,
				Items:   []OrderItem{},
			}
			orderList = append(orderList, oNo)
		}
		kitchenMap[oNo].Items = append(kitchenMap[oNo].Items, OrderItem{
			MenuName: menuName,
			Quantity: qty,
		})
	}

	result := []KitchenOrder{}
	for _, oNo := range orderList {
		result = append(result, *kitchenMap[oNo])
	}
	return result, nil
}