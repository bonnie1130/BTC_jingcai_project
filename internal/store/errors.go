package store

import "errors"

var (
	ErrInsufficientBalance = errors.New("余额不足")
	ErrNotFound            = errors.New("记录不存在")
	ErrAlreadySettled      = errors.New("市场已结算，请勿重复操作")
	ErrMarketExists        = errors.New("本群已有进行中的市场")
	ErrMarketClosed        = errors.New("市场已封盘")
)
