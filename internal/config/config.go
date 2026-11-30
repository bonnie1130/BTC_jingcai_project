package config

import (
	"fmt"
	"os"

	"gopkg.in/yaml.v3"
)

type Config struct {
	BotToken    string      `yaml:"bot_token"`
	Mode        string      `yaml:"mode"` // polling | webhook
	Webhook     WebhookCfg  `yaml:"webhook"`
	Database    DatabaseCfg `yaml:"database"`
	Market      MarketCfg   `yaml:"market"`
	SignupBonus int64       `yaml:"signup_bonus"`
	DailyBonus  int64       `yaml:"daily_bonus"`
	BannerPath  string      `yaml:"banner_path"` // 开盘广告图（空 = 纯文本播报）
	AdminKey    string      `yaml:"admin_key"`   // 后台访问密钥
	HTTPListen  string      `yaml:"http_listen"` // polling 模式下后台监听地址（默认仅本机 127.0.0.1:8080）
	AdminIDs    []int64     `yaml:"admin_ids"`
}

type WebhookCfg struct {
	PublicURL string `yaml:"public_url"`
	Listen    string `yaml:"listen"`
	Secret    string `yaml:"secret"`
}

type DatabaseCfg struct {
	Driver string `yaml:"driver"`
	DSN    string `yaml:"dsn"`
}

type MarketCfg struct {
	DefaultDurationSec     int64   `yaml:"default_duration_sec"`
	MinBet                 int64   `yaml:"min_bet"`
	MaxBet                 int64   `yaml:"max_bet"`
	SettleCheckIntervalSec int     `yaml:"settle_check_interval_sec"`
	PriceMin               float64 `yaml:"price_min"`          // 盘口价下限
	PriceMax               float64 `yaml:"price_max"`          // 盘口价上限
	AutoOpen               *bool   `yaml:"auto_open"`          // 自动开盘总开关（nil = 默认开启）
	AutoIntervalSec        int     `yaml:"auto_interval_sec"`  // 自动开盘间隔（对齐整点边界）
	SeedAmount             int64   `yaml:"seed_amount"`        // 开盘底仓：每边注入的平台资金（0 = 关闭）
	FeePercent             int64   `yaml:"fee_percent"`        // 平台手续费：按用户真实注金抽百分之几（0~50）
	PoolWeight             float64 `yaml:"pool_weight"`        // 盘口价中资金占比的权重（0~1）
	PriceSignalScale       float64 `yaml:"price_signal_scale"` // 行情信号敏感度（默认 600：现价 +0.1% 时信号约 0.65）
	BetCutoffSec           int64   `yaml:"bet_cutoff_sec"`     // 收盘前 N 秒停止下注（0 = 可下到收盘）
}

// AutoOpenEnabled 自动开盘总开关（未配置时默认开启）。
func (c *Config) AutoOpenEnabled() bool {
	return c.Market.AutoOpen == nil || *c.Market.AutoOpen
}

func Load(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read config: %w", err)
	}
	var c Config
	if err := yaml.Unmarshal(data, &c); err != nil {
		return nil, fmt.Errorf("parse config: %w", err)
	}
	c.applyDefaults()
	if err := c.validate(); err != nil {
		return nil, err
	}
	return &c, nil
}

func (c *Config) applyDefaults() {
	if c.Mode == "" {
		c.Mode = "polling"
	}
	if c.Database.Driver == "" {
		c.Database.Driver = "sqlite"
	}
	if c.Database.DSN == "" {
		c.Database.DSN = "btcupdown.db"
	}
	if c.Market.DefaultDurationSec == 0 {
		c.Market.DefaultDurationSec = 300
	}
	if c.Market.MinBet == 0 {
		c.Market.MinBet = 10
	}
	if c.Market.MaxBet == 0 {
		c.Market.MaxBet = 10000
	}
	if c.Market.SettleCheckIntervalSec == 0 {
		c.Market.SettleCheckIntervalSec = 5
	}
	if c.Market.PriceMin <= 0 || c.Market.PriceMin >= 0.5 {
		c.Market.PriceMin = 0.05
	}
	if c.Market.PriceMax <= 0.5 || c.Market.PriceMax >= 1 {
		c.Market.PriceMax = 0.95
	}
	if c.DailyBonus == 0 {
		c.DailyBonus = 200
	}
	if c.Market.PoolWeight <= 0 || c.Market.PoolWeight > 1 {
		c.Market.PoolWeight = 0.5
	}
	if c.Market.PriceSignalScale <= 0 {
		c.Market.PriceSignalScale = 600
	}
	if c.Market.AutoIntervalSec <= 0 {
		c.Market.AutoIntervalSec = 300
	}
	if c.Market.FeePercent < 0 {
		c.Market.FeePercent = 0
	}
	if c.Market.FeePercent > 50 {
		c.Market.FeePercent = 50
	}
	if c.Market.BetCutoffSec < 0 {
		c.Market.BetCutoffSec = 0
	}
	if c.HTTPListen == "" {
		c.HTTPListen = "127.0.0.1:8080"
	}
}

func (c *Config) validate() error {
	if c.AdminKey == "" || c.AdminKey == "change-me" || c.AdminKey == "admin" || len(c.AdminKey) < 12 {
		return fmt.Errorf("admin_key 未设置、为默认值或太短（至少 12 位），请改成随机字符串")
	}
	if c.Mode == "webhook" && (c.Webhook.Secret == "" || c.Webhook.Secret == "change-me") {
		return fmt.Errorf("webhook 模式必须设置 webhook.secret（且不能是默认值 change-me）")
	}
	if c.Market.MinBet > c.Market.MaxBet {
		return fmt.Errorf("market.min_bet 不能大于 max_bet")
	}
	return nil
}

func (c *Config) IsAdmin(userID int64) bool {
	for _, id := range c.AdminIDs {
		if id == userID {
			return true
		}
	}
	return false
}
