// Package telegram 轻量 Bot API 客户端（仅封装本项目所需能力）。
// 使用标准库实现，避免引入已停止维护的第三方库。
package telegram

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const defaultAPI = "https://api.telegram.org"

type Client struct {
	token  string
	api    string
	http   *http.Client
	offset int64 // long-polling 游标
}

func NewClient(token string) *Client {
	return &Client{
		token: token,
		api:   defaultAPI,
		http: &http.Client{
			Timeout: 65 * time.Second,
			// 国内网络需走代理：设置环境变量 HTTPS_PROXY=http://127.0.0.1:7890
			Transport: &http.Transport{Proxy: http.ProxyFromEnvironment},
		},
	}
}

// ---------- API 类型（只映射用到的字段） ----------

type User struct {
	ID        int64  `json:"id"`
	Username  string `json:"username"`
	FirstName string `json:"first_name"`
}

type Chat struct {
	ID int64 `json:"id"`
}

type Message struct {
	MessageID         int64    `json:"message_id"`
	From              *User    `json:"from"`
	Chat              *Chat    `json:"chat"`
	Text              string   `json:"text"`
	ReplyToMessage    *Message `json:"reply_to_message"`     // 被回复的消息（/add 回复充值用）
	MigrateFromChatID int64    `json:"migrate_from_chat_id"` // 群升级为超级群时的旧 chat id
}

type Update struct {
	UpdateID      int64          `json:"update_id"`
	Message       *Message       `json:"message"`
	CallbackQuery *CallbackQuery `json:"callback_query"` // 内联按钮点击
}

type CallbackQuery struct {
	ID      string   `json:"id"`
	From    *User    `json:"from"`
	Message *Message `json:"message"` // 按钮所在的原消息
	Data    string   `json:"data"`
}

// ---------- 内联键盘 ----------

type InlineKeyboardButton struct {
	Text         string `json:"text"`
	CallbackData string `json:"callback_data"`
}

type InlineKeyboardMarkup struct {
	InlineKeyboard [][]InlineKeyboardButton `json:"inline_keyboard"`
}

// ---------- 底层调用 ----------

func (c *Client) call(ctx context.Context, method string, payload any) (json.RawMessage, error) {
	body, _ := json.Marshal(payload)
	return c.post(ctx, method, "application/json", bytes.NewReader(body))
}

// post 底层 HTTP POST + Telegram 响应信封解析（JSON 与 multipart 共用）。
func (c *Client) post(ctx context.Context, method, contentType string, body io.Reader) (json.RawMessage, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		fmt.Sprintf("%s/bot%s/%s", c.api, c.token, method), body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", contentType)
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	var envelope struct {
		OK          bool            `json:"ok"`
		Description string          `json:"description"`
		Result      json.RawMessage `json:"result"`
	}
	if err := json.Unmarshal(data, &envelope); err != nil {
		return nil, err
	}
	if !envelope.OK {
		return nil, fmt.Errorf("telegram %s: %s", method, envelope.Description)
	}
	return envelope.Result, nil
}

// ---------- 业务方法 ----------

func (c *Client) SendMessage(ctx context.Context, chatID int64, text string) error {
	_, err := c.call(ctx, "sendMessage", map[string]any{
		"chat_id":    chatID,
		"text":       text,
		"parse_mode": "HTML",
	})
	return err
}

// SendMessageWithKeyboard 发送带内联按钮的消息。
func (c *Client) SendMessageWithKeyboard(ctx context.Context, chatID int64, text string, kb *InlineKeyboardMarkup) error {
	_, err := c.call(ctx, "sendMessage", map[string]any{
		"chat_id":      chatID,
		"text":         text,
		"parse_mode":   "HTML",
		"reply_markup": kb,
	})
	return err
}

// AnswerCallbackQuery 应答回调（消除按钮加载动画，可弹 toast 提示）。
func (c *Client) AnswerCallbackQuery(ctx context.Context, callbackID, text string) error {
	_, err := c.call(ctx, "answerCallbackQuery", map[string]any{
		"callback_query_id": callbackID,
		"text":              text,
		"show_alert":        false,
	})
	return err
}

// EditMessageText 编辑已发送消息的文本（按钮确认后更新预览消息）。
func (c *Client) EditMessageText(ctx context.Context, chatID, messageID int64, text string) error {
	return c.EditMessageTextWithKeyboard(ctx, chatID, messageID, text, nil)
}

// EditMessageTextWithKeyboard 编辑消息文本并替换按钮（kb 为 nil 时移除按钮）。
// 内容与原消息完全相同时 Telegram 会返回 "message is not modified"，这里视为成功。
func (c *Client) EditMessageTextWithKeyboard(ctx context.Context, chatID, messageID int64, text string, kb *InlineKeyboardMarkup) error {
	payload := map[string]any{
		"chat_id":                  chatID,
		"message_id":               messageID,
		"text":                     text,
		"parse_mode":               "HTML",
		"disable_web_page_preview": true,
	}
	if kb != nil {
		payload["reply_markup"] = kb
	}
	_, err := c.call(ctx, "editMessageText", payload)
	if err != nil && strings.Contains(err.Error(), "message is not modified") {
		return nil
	}
	return err
}

// SendPhoto 发送本地图片（multipart 上传）+ 富文本 caption（HTML 模式）。
func (c *Client) SendPhoto(ctx context.Context, chatID int64, photoPath, caption string) error {
	return c.SendPhotoWithKeyboard(ctx, chatID, photoPath, caption, nil)
}

// SendPhotoWithKeyboard 发送图片 + caption + 内联按钮。
func (c *Client) SendPhotoWithKeyboard(ctx context.Context, chatID int64, photoPath, caption string, kb *InlineKeyboardMarkup) error {
	f, err := os.Open(photoPath)
	if err != nil {
		return err
	}
	defer f.Close()

	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	_ = w.WriteField("chat_id", strconv.FormatInt(chatID, 10))
	_ = w.WriteField("caption", caption)
	_ = w.WriteField("parse_mode", "HTML")
	if kb != nil {
		if raw, err := json.Marshal(kb); err == nil {
			_ = w.WriteField("reply_markup", string(raw))
		}
	}
	part, err := w.CreateFormFile("photo", filepath.Base(photoPath))
	if err != nil {
		return err
	}
	if _, err := io.Copy(part, f); err != nil {
		return err
	}
	if err := w.Close(); err != nil {
		return err
	}

	_, err = c.post(ctx, "sendPhoto", w.FormDataContentType(), &buf)
	return err
}

func (c *Client) SetWebhook(ctx context.Context, url, secret string) error {
	_, err := c.call(ctx, "setWebhook", map[string]any{
		"url":          url,
		"secret_token": secret,
	})
	return err
}

// BotCommand 命令菜单项（setMyCommands 用）。
type BotCommand struct {
	Command     string `json:"command"`
	Description string `json:"description"`
}

// SetCommands 设置机器人的命令菜单（用户输入 / 时自动提示）。
func (c *Client) SetCommands(ctx context.Context, cmds []BotCommand) error {
	_, err := c.call(ctx, "setMyCommands", map[string]any{"commands": cmds})
	return err
}

// GetUpdates long-polling 拉取一批更新，并推进 offset。
func (c *Client) GetUpdates(ctx context.Context) ([]Update, error) {
	raw, err := c.call(ctx, "getUpdates", map[string]any{
		"offset":  c.offset,
		"timeout": 50,
	})
	if err != nil {
		return nil, err
	}
	var ups []Update
	if err := json.Unmarshal(raw, &ups); err != nil {
		return nil, err
	}
	for _, u := range ups {
		if u.UpdateID >= c.offset {
			c.offset = u.UpdateID + 1
		}
	}
	return ups, nil
}

// PollLoop 阻塞式长轮询循环，逐条回调 handler。
func (c *Client) PollLoop(ctx context.Context, handler func(ctx context.Context, u Update)) {
	for {
		select {
		case <-ctx.Done():
			return
		default:
		}
		ups, err := c.GetUpdates(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			log.Printf("[telegram] getUpdates 失败（5s 后重试）: %v", err)
			time.Sleep(3 * time.Second)
			continue
		}
		for _, u := range ups {
			handler(ctx, u)
		}
	}
}
