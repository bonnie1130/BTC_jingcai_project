package server

// adminHTML 后台单文件页面（原生 JS/Canvas，无外部依赖，中英双语）。
//
// 页面结构：
//
//	总览   —— 运营卡片 + 账务卡片 + 进行中市场（含盘口价拆解）+ BTC K 线
//	玩家   —— 玩家列表（可搜索）→ 详情：统计 / 调整余额（必填备注）/ 下注记录 / 资金流水
//	订单   —— 全部进行中的注单
//	注单   —— 最近 300 笔注单
//	报表   —— 每期账务：注金、滚入、手续费、返还、滚出、平台收益
//	流水   —— 注册 / 签到 / 充值 / 提现 / 后台调整
//	规则   —— 当前参数 + 盘口价公式 + 试算器
//
// 所有动态数据都通过 textContent 写入，不拼 HTML。
const adminHTML = `<!DOCTYPE html>
<html lang="zh-CN">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<title>BTCupdown 管理后台</title>
<style>
:root{--gold:#f0b90b;--bg:#0e1117;--card:#161b26;--bd:#232b3b;--up:#26a69a;--dn:#ef5350;--tx:#d8dee9;--sub:#8b95a7}
*{box-sizing:border-box;margin:0;padding:0}
body{background:var(--bg);color:var(--tx);font-family:"Segoe UI","Microsoft YaHei",sans-serif;padding:24px}
h1{font-size:22px;color:var(--gold);margin-bottom:4px}
.sub{color:var(--sub);font-size:12px;margin-bottom:20px}
.cards{display:grid;grid-template-columns:repeat(auto-fill,minmax(170px,1fr));gap:12px;margin-bottom:16px}
.card{background:var(--card);border:1px solid var(--bd);border-radius:10px;padding:12px 16px}
.card .k{font-size:12px;color:var(--sub)}
.card .v{font-size:20px;font-weight:700;margin-top:4px;font-variant-numeric:tabular-nums}
.card .d{font-size:11px;color:var(--sub);margin-top:2px}
.v.gold{color:var(--gold)}.v.pos{color:var(--up)}.v.neg{color:var(--dn)}
.group-title{font-size:12px;color:var(--sub);margin:4px 0 8px;letter-spacing:.5px}
.panel{background:var(--card);border:1px solid var(--bd);border-radius:10px;padding:16px;margin-bottom:20px}
.panel h2{font-size:14px;color:var(--gold);margin-bottom:12px}
/* ---- K 线（币安配色） ---- */
.kpanel{background:#181a20;border:1px solid #2b3139;border-radius:10px;margin-bottom:20px;overflow:hidden}
.khead{display:flex;flex-wrap:wrap;align-items:center;gap:8px 28px;padding:14px 18px;border-bottom:1px solid #2b3139}
.ksym{font-size:18px;font-weight:700;color:#eaecef}
.ksym small{font-size:12px;color:#848e9c;font-weight:400;margin-left:6px}
.klast{font-size:24px;font-weight:700;font-variant-numeric:tabular-nums}
.kstat .k{font-size:11px;color:#848e9c}
.kstat .v{font-size:13px;color:#eaecef;margin-top:2px;font-variant-numeric:tabular-nums}
.kbar{display:flex;flex-wrap:wrap;align-items:center;gap:4px 14px;padding:8px 18px;border-bottom:1px solid #2b3139}
.kiv{background:none;border:none;color:#848e9c;font-size:13px;padding:4px 8px;cursor:pointer;border-radius:4px}
.kiv:hover{color:#eaecef}
.kiv.active{color:#f0b90b;background:#2b3139}
.khint{margin-left:auto;font-size:11px;color:#5e6673}
.klegend{display:flex;flex-wrap:wrap;gap:4px 14px;padding:8px 18px 0;font-size:12px;color:#848e9c;font-variant-numeric:tabular-nums;min-height:26px}
.klegend b{font-weight:500;color:#eaecef;margin-left:3px}
.kup{color:#0ecb81!important}.kdn{color:#f6465d!important}
#chart{width:100%;height:480px;display:block;cursor:crosshair;touch-action:none}
#chart.drag{cursor:grabbing}
.tw{overflow:auto}
table{width:100%;border-collapse:collapse;font-size:13px}
th,td{padding:8px 10px;text-align:right;border-bottom:1px solid var(--bd);white-space:nowrap;font-variant-numeric:tabular-nums}
th.l,td.l{text-align:left}
th{color:var(--sub);font-weight:600}
tr:hover td{background:#1b2231}
tr.click{cursor:pointer}
.pos{color:var(--up)}.neg{color:var(--dn)}.muted{color:var(--sub)}
.empty{color:var(--sub);text-align:center!important;padding:20px}
.lang{position:fixed;top:20px;right:24px;display:flex;gap:6px;z-index:9}
.btn{background:var(--card);border:1px solid var(--bd);color:var(--sub);border-radius:6px;padding:6px 14px;cursor:pointer;font-size:13px}
.btn.active,.btn:hover{color:var(--gold);border-color:var(--gold)}
.btn.danger{color:var(--dn);border-color:var(--dn)}
.nav{display:flex;gap:8px;margin-bottom:20px;flex-wrap:wrap}
.nav .btn{padding:8px 18px;font-size:14px;border-radius:8px}
.row{display:flex;gap:10px;align-items:center;flex-wrap:wrap}
.pd-head{display:flex;justify-content:space-between;align-items:center;margin-bottom:14px;gap:10px;flex-wrap:wrap}
.pd-head h2{font-size:16px;margin:0}
input{background:var(--bg);border:1px solid var(--bd);color:var(--tx);border-radius:6px;padding:7px 10px;font-size:13px}
.hint{color:var(--sub);font-size:12px;line-height:1.7}
.formula{background:var(--bg);border:1px solid var(--bd);border-radius:8px;padding:12px 14px;font-family:Consolas,monospace;font-size:13px;line-height:1.9;white-space:pre-wrap;margin:8px 0 12px}
.kv{display:grid;grid-template-columns:repeat(auto-fill,minmax(220px,1fr));gap:8px 16px;font-size:13px}
.kv div span{color:var(--sub)}
.tag{display:inline-block;font-size:11px;padding:1px 6px;border-radius:4px;border:1px solid var(--bd);color:var(--sub);margin-left:4px}
.bar{height:6px;background:var(--dn);border-radius:3px;overflow:hidden;min-width:80px}
.bar i{display:block;height:100%;background:var(--up)}
.confirm{display:flex;gap:8px;align-items:center}
</style>
</head>
<body>
<div class="lang"><button class="btn" id="btn-zh" onclick="setLang('zh')">中</button><button class="btn" id="btn-en" onclick="setLang('en')">EN</button><button class="btn" onclick="logout()" data-i18n="logout"></button></div>
<h1 data-i18n="title"></h1>
<div class="sub"><span data-i18n="sub"></span> <span id="ts">--</span></div>

<div class="nav" id="nav">
  <button class="btn active" data-nav="overview" data-i18n="nav_overview"></button>
  <button class="btn" data-nav="players" data-i18n="nav_players"></button>
  <button class="btn" data-nav="orders" data-i18n="nav_orders"></button>
  <button class="btn" data-nav="bets" data-i18n="nav_bets"></button>
  <button class="btn" data-nav="report" data-i18n="nav_report"></button>
  <button class="btn" data-nav="ledger" data-i18n="nav_ledger"></button>
  <button class="btn" data-nav="rules" data-i18n="nav_rules"></button>
</div>

<!-- 总览 -->
<div class="tab" id="tab-overview">
  <div class="group-title" data-i18n="grp_ops"></div>
  <div class="cards">
    <div class="card"><div class="k" data-i18n="c_price"></div><div class="v gold" id="c-price">--</div></div>
    <div class="card"><div class="k" data-i18n="c_live"></div><div class="v" id="c-live">--</div></div>
    <div class="card"><div class="k" data-i18n="c_active"></div><div class="v" id="c-active">--</div><div class="d" id="c-active-d"></div></div>
    <div class="card"><div class="k" data-i18n="c_users"></div><div class="v" id="c-users">--</div></div>
  </div>
  <div class="group-title" data-i18n="grp_books"></div>
  <div class="cards">
    <div class="card"><div class="k" data-i18n="c_staked"></div><div class="v" id="c-staked">--</div><div class="d" id="c-rounds"></div></div>
    <div class="card"><div class="k" data-i18n="c_payouts"></div><div class="v" id="c-payouts">--</div></div>
    <div class="card"><div class="k" data-i18n="c_fee"></div><div class="v" id="c-fee">--</div></div>
    <div class="card"><div class="k" data-i18n="c_pl"></div><div class="v" id="c-pl">--</div><div class="d" data-i18n="c_pl_d"></div></div>
    <div class="card"><div class="k" data-i18n="c_balances"></div><div class="v gold" id="c-balances">--</div><div class="d" data-i18n="c_balances_d"></div></div>
    <div class="card"><div class="k" data-i18n="c_carry"></div><div class="v" id="c-carry">--</div><div class="d" data-i18n="c_carry_d"></div></div>
  </div>
  <div class="kpanel">
    <div class="khead">
      <div class="ksym">BTC/USDT<small>Binance</small></div>
      <div class="klast" id="k-last">--</div>
      <div class="kstat"><div class="k" data-i18n="k_24chg"></div><div class="v" id="k-chg">--</div></div>
      <div class="kstat"><div class="k" data-i18n="k_24high"></div><div class="v" id="k-high">--</div></div>
      <div class="kstat"><div class="k" data-i18n="k_24low"></div><div class="v" id="k-low">--</div></div>
      <div class="kstat"><div class="k" data-i18n="k_24vol"></div><div class="v" id="k-vol">--</div></div>
      <div class="kstat"><div class="k" data-i18n="k_24qvol"></div><div class="v" id="k-qvol">--</div></div>
    </div>
    <div class="kbar" id="k-ivs">
      <button class="kiv" data-iv="1s"></button>
      <button class="kiv" data-iv="15m"></button>
      <button class="kiv" data-iv="1h"></button>
      <button class="kiv" data-iv="4h"></button>
      <button class="kiv" data-iv="1d"></button>
      <span class="khint" data-i18n="k_hint"></span>
    </div>
    <div class="klegend" id="k-legend"></div>
    <canvas id="chart"></canvas>
  </div>
  <div class="panel"><h2 data-i18n="p_live"></h2><div class="tw"><table id="t-live"></table></div>
    <div class="hint" style="margin-top:8px" data-i18n="live_hint"></div></div>
</div>

<!-- 玩家 -->
<div class="tab" id="tab-players" hidden>
  <div class="panel" id="players-list">
    <div class="pd-head"><h2 style="color:var(--gold)" data-i18n="p_players"></h2>
      <input id="p-search" data-i18n-ph="search_ph" oninput="renderPlayers()" style="width:220px"></div>
    <div class="hint" data-i18n="players_hint" style="margin-bottom:8px"></div>
    <div class="tw"><table id="t-players"></table></div>
  </div>
  <div class="panel" id="player-detail" hidden>
    <div class="pd-head"><h2 id="pd-name">--</h2><button class="btn" onclick="showPlayerList()" data-i18n="btn_back"></button></div>
    <div class="cards">
      <div class="card"><div class="k" data-i18n="th_balance"></div><div class="v gold" id="pd-balance">--</div></div>
      <div class="card"><div class="k" data-i18n="th_net"></div><div class="v" id="pd-net">--</div><div class="d" data-i18n="net_d"></div></div>
      <div class="card"><div class="k" data-i18n="th_record"></div><div class="v" id="pd-record">--</div></div>
      <div class="card"><div class="k" data-i18n="th_staked"></div><div class="v" id="pd-staked">--</div></div>
      <div class="card"><div class="k" data-i18n="th_joined"></div><div class="v" id="pd-joined" style="font-size:15px">--</div></div>
    </div>
    <div class="panel" style="background:var(--bg)">
      <h2 data-i18n="p_adjust"></h2>
      <div class="row">
        <input type="number" id="pd-delta" placeholder="±" style="width:130px">
        <input id="pd-note" data-i18n-ph="note_ph" style="width:260px" maxlength="200">
        <span class="confirm" id="pd-confirm-box">
          <button class="btn" onclick="askAdjust()" data-i18n="btn_apply"></button>
        </span>
        <span id="pd-bal-msg" style="font-size:13px"></span>
      </div>
      <div class="hint" style="margin-top:6px" data-i18n="bal_hint"></div>
    </div>
    <h2 data-i18n="p_pbets" style="font-size:14px;color:var(--gold);margin:6px 0 10px"></h2>
    <div class="tw"><table id="t-pbets"></table></div>
    <h2 data-i18n="p_pledger" style="font-size:14px;color:var(--gold);margin:18px 0 10px"></h2>
    <div class="tw"><table id="t-pledger"></table></div>
  </div>
</div>

<div class="tab" id="tab-orders" hidden><div class="panel"><h2 data-i18n="p_orders"></h2><div class="tw"><table id="t-orders"></table></div></div></div>
<div class="tab" id="tab-bets" hidden><div class="panel"><h2 data-i18n="p_bets"></h2><div class="tw"><table id="t-bets"></table></div></div></div>
<div class="tab" id="tab-report" hidden><div class="panel"><h2 data-i18n="p_report"></h2>
  <div class="hint" data-i18n="report_hint" style="margin-bottom:8px"></div><div class="tw"><table id="t-report"></table></div></div></div>
<div class="tab" id="tab-ledger" hidden><div class="panel"><h2 data-i18n="p_ledger"></h2><div class="tw"><table id="t-ledger"></table></div></div></div>

<!-- 规则 -->
<div class="tab" id="tab-rules" hidden>
  <div class="panel"><h2 data-i18n="p_params"></h2><div class="kv" id="rules-kv"></div></div>
  <div class="panel"><h2 data-i18n="p_formula"></h2>
    <div class="formula" id="formula"></div>
    <div class="hint" id="formula-notes"></div>
  </div>
  <div class="panel"><h2 data-i18n="p_calc"></h2>
    <div class="row">
      <label class="hint" data-i18n="calc_up"></label><input type="number" id="k-up" value="300" style="width:110px" oninput="calc()">
      <label class="hint" data-i18n="calc_down"></label><input type="number" id="k-down" value="100" style="width:110px" oninput="calc()">
      <label class="hint" data-i18n="calc_chg"></label><input type="number" id="k-chg" value="0.05" step="0.01" style="width:110px" oninput="calc()">
    </div>
    <div class="formula" id="calc-out" style="margin-top:12px"></div>
  </div>
</div>

<script>
const $=id=>document.getElementById(id);
const fmt=n=>Number(n||0).toLocaleString();
const fp=(n,d=2)=>Number(n||0).toFixed(d);
const sgn=n=>(n>0?'+':'')+fmt(n);

const I18N={zh:{
title:'🎲 BTCupdown 管理后台',sub:'数据每 10 秒自动刷新 · 最近刷新',logout:'退出',
nav_overview:'总览',nav_players:'玩家',nav_orders:'进行中订单',nav_bets:'注单',nav_report:'每期报表',nav_ledger:'资金流水',nav_rules:'规则与盘口',
grp_ops:'运营',grp_books:'账务（全部历史）',
c_price:'BTC 现价',c_live:'进行中市场',c_active:'进行中注金',c_users:'注册用户',
c_staked:'累计用户注金',c_payouts:'累计返还（赔付+退款）',c_fee:'累计手续费',c_pl:'平台净收益',c_pl_d:'手续费 − 底仓亏损 ± 取整',
c_balances:'玩家余额合计',c_balances_d:'平台对玩家的负债',c_carry:'滚存奖池合计',c_carry_d:'各群待下一期发放',
p_live:'⏱ 进行中市场',
k_24chg:'24h 涨跌',k_24high:'24h 最高',k_24low:'24h 最低',k_24vol:'24h 成交量(BTC)',k_24qvol:'24h 成交额(USDT)',
k_hint:'滚轮缩放 · 拖动平移 · 双击回到最新',k_open:'开',k_high:'高',k_low:'低',k_close:'收',k_chg:'涨跌幅',k_amp:'振幅',k_vol:'量',k_mkopen:'开盘',
iv_1s:'1秒',iv_15m:'15分',iv_1h:'1小时',iv_4h:'4小时',iv_1d:'1天',
live_hint:'资金信号 = 涨注金占比；行情信号 = sigmoid(敏感度 × 涨跌幅)；涨价 = 两者按权重融合后截断。详见「规则与盘口」。',
p_players:'👤 玩家',search_ph:'搜索 ID / 名字 / 用户名',players_hint:'点击行查看详情、调整余额',
btn_back:'← 返回列表',p_adjust:'调整余额',note_ph:'备注（必填，例如：线下充值 / 补偿）',btn_apply:'调整',
bal_hint:'正数 = 上分，负数 = 下分。每次调整都会写入资金流水。',
confirm_q:'确认给 {u} {d} 积分？',yes:'确认',no:'取消',
bal_ok:'✅ 已调整，当前余额 ',bal_insufficient:'❌ 余额不足',bal_invalid:'⚠️ 请输入非零整数',bal_note:'⚠️ 请填写备注',
p_pbets:'下注记录',p_pledger:'资金流水',net_d:'只计已结算注单',
p_orders:'🛒 进行中的注单（全部）',p_bets:'🧾 最近 300 笔注单',p_report:'📋 每期报表（最近 300 期）',p_ledger:'💳 资金流水（最近 300 条）',
report_hint:'平台收益 = 本期注金 + 滚入 − 返还 − 滚出。标「估」的是升级前的旧数据，按手续费率估算。',
p_params:'⚙️ 当前参数（config.yaml）',p_formula:'📐 盘口价计算',p_calc:'🧮 盘口试算',
calc_up:'涨方注金',calc_down:'跌方注金',calc_chg:'BTC 较开盘涨跌 %',
th_id:'ID',th_name:'名字',th_username:'用户名',th_balance:'余额',th_bets:'注单数',th_record:'赢/输/进行中',th_net:'已结算盈亏',th_staked:'累计注金',th_joined:'注册时间',
th_betid:'注单',th_player:'玩家',th_side:'方向',th_amount:'注额',th_locked:'成交价',th_shares:'份数',th_status:'状态',th_payout:'返还',th_round:'期号',th_group:'群',th_time:'时间',
th_open:'开盘价',th_close:'收盘价',th_now:'现价',th_chg:'涨跌',th_result:'结果',th_up:'涨注金',th_down:'跌注金',th_carry_in:'滚入',th_fee:'手续费',th_carry_out:'滚出',th_pl:'平台收益',th_settled:'结算时间',
th_money:'资金信号',th_signal:'行情信号',th_pup:'涨价',th_pdown:'跌价',th_left:'停止下注',th_bettors:'人数',
th_type:'类型',th_after:'变动后余额',th_operator:'操作人',th_note:'备注',
tx_signup_bonus:'注册赠送',tx_daily_bonus:'签到',tx_deposit:'充值',tx_withdraw:'提现',tx_admin_adjust:'后台调整',
op_admin:'后台',op_sys:'系统',
loading:'加载中…',nodata:'暂无数据',est:'估',stopped:'已停止',waiting:'待结算',
side_up:'📈 涨',side_down:'📉 跌',out_up:'🟢 涨',out_down:'🔴 跌/平',out_void:'⚪ 流局',
st_active:'⏳ 进行中',st_won:'✅ 赢',st_lost:'❌ 输',st_refunded:'↩️ 退款',
r_fee:'手续费率',r_weight:'资金信号权重 w',r_scale:'行情敏感度 scale',r_range:'价格区间',r_cutoff:'收盘前停止下注',r_bet:'单注范围',r_seed:'开盘底仓/边',r_interval:'自动开盘间隔',r_signup:'注册赠送',r_daily:'签到奖励',sec:'秒'
},en:{
title:'🎲 BTCupdown Admin',sub:'Auto refresh every 10s · Last update',logout:'Logout',
nav_overview:'Overview',nav_players:'Players',nav_orders:'Open Orders',nav_bets:'Bets',nav_report:'Round Report',nav_ledger:'Ledger',nav_rules:'Rules & Pricing',
grp_ops:'Operations',grp_books:'Books (all time)',
c_price:'BTC Price',c_live:'Live Markets',c_active:'Active Stakes',c_users:'Users',
c_staked:'Total Staked',c_payouts:'Total Returned',c_fee:'Fee Income',c_pl:'Platform Net',c_pl_d:'fees − seed loss ± rounding',
c_balances:'Player Balances',c_balances_d:'owed to players',c_carry:'Carry-over Pools',c_carry_d:'waiting for next round',
p_live:'⏱ Live Markets',
k_24chg:'24h Change',k_24high:'24h High',k_24low:'24h Low',k_24vol:'24h Vol(BTC)',k_24qvol:'24h Vol(USDT)',
k_hint:'Scroll to zoom · drag to pan · double-click for latest',k_open:'O',k_high:'H',k_low:'L',k_close:'C',k_chg:'Change',k_amp:'Range',k_vol:'Vol',k_mkopen:'open',
iv_1s:'1s',iv_15m:'15m',iv_1h:'1H',iv_4h:'4H',iv_1d:'1D',
live_hint:'Money = UP share of stakes; Signal = sigmoid(scale × change); UP price = weighted blend, clamped. See Rules & Pricing.',
p_players:'👤 Players',search_ph:'Search id / name / username',players_hint:'Click a row for details and balance adjustment',
btn_back:'← Back',p_adjust:'Adjust Balance',note_ph:'Note (required)',btn_apply:'Adjust',
bal_hint:'Positive credits, negative debits. Every adjustment is written to the ledger.',
confirm_q:'Apply {d} to {u}?',yes:'Confirm',no:'Cancel',
bal_ok:'✅ Done, balance ',bal_insufficient:'❌ Insufficient balance',bal_invalid:'⚠️ Enter a non-zero integer',bal_note:'⚠️ Note is required',
p_pbets:'Bets',p_pledger:'Ledger',net_d:'settled bets only',
p_orders:'🛒 All Active Bets',p_bets:'🧾 Last 300 Bets',p_report:'📋 Round Report (last 300)',p_ledger:'💳 Ledger (last 300)',
report_hint:'Platform P&L = staked + carry-in − returned − carry-out. Rows tagged "est" are legacy data estimated from the fee rate.',
p_params:'⚙️ Current Parameters',p_formula:'📐 Price Formula',p_calc:'🧮 Price Calculator',
calc_up:'UP stakes',calc_down:'DOWN stakes',calc_chg:'BTC change %',
th_id:'ID',th_name:'Name',th_username:'Username',th_balance:'Balance',th_bets:'Bets',th_record:'W/L/Open',th_net:'Settled P&L',th_staked:'Staked',th_joined:'Joined',
th_betid:'Bet',th_player:'Player',th_side:'Side',th_amount:'Amount',th_locked:'Price',th_shares:'Shares',th_status:'Status',th_payout:'Returned',th_round:'Round',th_group:'Group',th_time:'Time',
th_open:'Open',th_close:'Close',th_now:'Now',th_chg:'Chg',th_result:'Result',th_up:'UP',th_down:'DOWN',th_carry_in:'Carry in',th_fee:'Fee',th_carry_out:'Carry out',th_pl:'Platform',th_settled:'Settled',
th_money:'Money',th_signal:'Signal',th_pup:'UP px',th_pdown:'DOWN px',th_left:'Bets close',th_bettors:'Players',
th_type:'Type',th_after:'Balance after',th_operator:'Operator',th_note:'Note',
tx_signup_bonus:'Signup',tx_daily_bonus:'Daily',tx_deposit:'Deposit',tx_withdraw:'Withdraw',tx_admin_adjust:'Admin adjust',
op_admin:'Admin panel',op_sys:'System',
loading:'Loading…',nodata:'No data',est:'est',stopped:'closed',waiting:'settling',
side_up:'📈 UP',side_down:'📉 DOWN',out_up:'🟢 UP',out_down:'🔴 DOWN/FLAT',out_void:'⚪ Void',
st_active:'⏳ Active',st_won:'✅ Won',st_lost:'❌ Lost',st_refunded:'↩️ Refunded',
r_fee:'Fee',r_weight:'Money weight w',r_scale:'Signal scale',r_range:'Price range',r_cutoff:'Bet cutoff',r_bet:'Bet range',r_seed:'Seed / side',r_interval:'Auto interval',r_signup:'Signup bonus',r_daily:'Daily bonus',sec:'s'
}};
let lang='zh';try{lang=localStorage.getItem('lang')||'zh';}catch(e){}
const t=k=>(I18N[lang]&&I18N[lang][k])||I18N.zh[k]||k;
const roundLabel=m=>lang==='en'?('#'+m.period_no+' · '+m.period_date):(m.period_date+'第'+m.period_no+'期');
const sideTxt=s=>s==='up'?t('side_up'):t('side_down');
const statusTxt=s=>({active:t('st_active'),won:t('st_won'),lost:t('st_lost'),refunded:t('st_refunded')}[s]||s);
const outTxt=o=>o==='up'?t('out_up'):(o==='down'?t('out_down'):t('out_void'));
const pnCls=n=>n>0?'pos':(n<0?'neg':'');

async function getJSON(u){
  const r=await fetch(u,{credentials:'same-origin'});
  if(r.status===401){location.href='/admin/';throw new Error('401');}
  return r.json();
}

// 通用表格：cols = [{h:表头key, v:取值函数, cls:样式函数, l:左对齐}]
function table(id,cols,rows,onClick){
  const tb=$(id);tb.textContent='';
  const thead=tb.createTHead().insertRow();
  cols.forEach(c=>{const th=document.createElement('th');th.textContent=t(c.h);if(c.l)th.className='l';thead.appendChild(th);});
  const body=tb.createTBody();
  if(!rows||!rows.length){const td=body.insertRow().insertCell();td.colSpan=cols.length;td.className='empty';td.textContent=t('nodata');return;}
  for(const r of rows){
    const tr=body.insertRow();
    if(onClick){tr.className='click';tr.onclick=()=>onClick(r);}
    cols.forEach(c=>{
      const td=tr.insertCell();const v=c.v(r);
      if(v instanceof Node)td.appendChild(v);else td.textContent=v==null?'':v;
      td.className=[c.l?'l':'',c.cls?c.cls(r):''].join(' ');
    });
  }
}
function tagged(text,tag){const s=document.createElement('span');s.textContent=text;if(tag){const g=document.createElement('span');g.className='tag';g.textContent=tag;s.appendChild(g);}return s;}
function splitBar(up,down){const total=up+down;const d=document.createElement('div');d.className='bar';const i=document.createElement('i');i.style.width=(total>0?up/total*100:50)+'%';d.appendChild(i);return d;}

// ---------- 总览 ----------
let RULES=null;
async function refreshOverview(){
  try{
    const r=await getJSON('api/overview');const s=r.totals;RULES=r.rules;
    $('c-price').textContent=r.price?fp(r.price):'--';
    $('c-live').textContent=r.live.length;
    $('c-active').textContent=fmt(s.ActiveStakes);$('c-active-d').textContent=fmt(s.ActiveBets)+' '+t('th_bets');
    $('c-users').textContent=fmt(s.Users);
    $('c-staked').textContent=fmt(s.RealStaked);
    $('c-rounds').textContent=fmt(s.SettledMarkets)+(lang==='en'?' rounds, ':' 期，')+fmt(s.VoidMarkets)+(lang==='en'?' void':' 流局');
    $('c-payouts').textContent=fmt(s.Payouts);
    $('c-fee').textContent=fmt(s.FeeIncome);
    const pl=$('c-pl');pl.textContent=sgn(s.PlatformPL);pl.className='v '+pnCls(s.PlatformPL);
    $('c-balances').textContent=fmt(s.UserBalances);
    $('c-carry').textContent=fmt(s.CarryPool);
    table('t-live',[
      {h:'th_round',v:m=>roundLabel(m),l:1},{h:'th_group',v:m=>m.chat,l:1},
      {h:'th_open',v:m=>fp(m.open)},{h:'th_now',v:m=>m.current?fp(m.current):'--'},
      {h:'th_chg',v:m=>(m.change_pct>0?'+':'')+fp(m.change_pct,3)+'%',cls:m=>pnCls(m.change_pct)},
      {h:'th_up',v:m=>fmt(m.real_up),cls:()=>'pos'},{h:'',v:m=>splitBar(m.real_up,m.real_down)},{h:'th_down',v:m=>fmt(m.real_down),cls:()=>'neg'},
      {h:'th_carry_in',v:m=>m.carry_in?fmt(m.carry_in):'—'},
      {h:'th_bettors',v:m=>m.bettors+' / '+m.bet_count},
      {h:'th_money',v:m=>fp(m.money,3)},{h:'th_signal',v:m=>fp(m.signal,3)},
      {h:'th_pup',v:m=>fp(m.price_up),cls:()=>'pos'},{h:'th_pdown',v:m=>fp(m.price_down),cls:()=>'neg'},
      {h:'th_left',v:m=>m.status==='closed'?t('waiting'):(m.secs_left>0?fmtLeft(m.secs_left):t('stopped'))}
    ],r.live);
    renderRules();
    stamp();
  }catch(e){console.error(e);}
}
function fmtLeft(s){const m=Math.floor(s/60),x=s%60;return (m?m+'m ':'')+x+'s';}
function stamp(){$('ts').textContent=new Date().toLocaleTimeString();}

// ---------- K 线（币安风格：周期切换 / MA / 成交量 / 十字光标 / 缩放平移） ----------
const KC={bg:'#181a20',grid:'#22272e',axis:'#848e9c',text:'#eaecef',up:'#0ecb81',dn:'#f6465d',
  upVol:'rgba(14,203,129,.45)',dnVol:'rgba(246,70,93,.45)',ma7:'#f0b90b',ma25:'#e377c2',ma99:'#9b8cf2',
  cross:'#5e6673',label:'#474d57',mk:'#3a8ef6'};
const IVS=['1s','15m','1h','4h','1d'];
const IV_REFRESH={'1s':2000,'15m':10000,'1h':15000,'4h':30000,'1d':60000};
const CH={ks:[],iv:'1s',vis:120,off:0,hover:-1,my:-1,ma:{},markets:[],drag:null,timer:null,busy:false};
try{const v=localStorage.getItem('kiv');if(IVS.includes(v))CH.iv=v;}catch(e){}

function calcMA(ks,n){const out=new Array(ks.length).fill(null);let s=0;
  for(let i=0;i<ks.length;i++){s+=ks[i].close;if(i>=n)s-=ks[i-n].close;if(i>=n-1)out[i]=s/n;}return out;}
function niceStep(range,count){const raw=range/count,p=Math.pow(10,Math.floor(Math.log10(raw))),f=raw/p;
  return (f<1.5?1:f<3?2:f<7?5:10)*p;}
function decimals(step){return step>=1?0:Math.min(6,Math.ceil(-Math.log10(step)));}
const pad2=n=>String(n).padStart(2,'0');
function fmtKTime(ms,full){const d=new Date(ms),hm=pad2(d.getHours())+':'+pad2(d.getMinutes()),md=pad2(d.getMonth()+1)+'-'+pad2(d.getDate());
  switch(CH.iv){
    case '1s':return full?md+' '+hm+':'+pad2(d.getSeconds()):hm+':'+pad2(d.getSeconds());
    case '1d':return full?d.getFullYear()+'-'+md:md;
    default:return full?md+' '+hm:(d.getHours()===0&&d.getMinutes()===0?md:hm);
  }}
function fmtVol(v){return v>=1e9?fp(v/1e9)+'B':v>=1e6?fp(v/1e6)+'M':v>=1e3?fp(v/1e3)+'K':fp(v,v<10?3:2);}

function chartGeom(){
  const cv=$('chart'),W=cv.clientWidth||800,H=cv.clientHeight||480;
  const padT=10,padB=26,padR=78,cw=W-padR,total=H-padT-padB,volH=Math.round(total*.2),gap=10;
  return {cv,W,H,padT,padB,padR,cw,priceH:total-volH-gap,volTop:padT+total-volH,volH};
}
function visibleRange(){const n=CH.ks.length,vis=Math.min(CH.vis,n),end=n-CH.off;return {start:Math.max(0,end-vis),end,vis:Math.max(vis,1)};}

function drawChart(){
  const G=chartGeom(),dpr=window.devicePixelRatio||1,{cv,W,H,padT,cw,priceH,volTop,volH}=G;
  cv.width=W*dpr;cv.height=H*dpr;
  const g=cv.getContext('2d');g.setTransform(dpr,0,0,dpr,0,0);
  g.fillStyle=KC.bg;g.fillRect(0,0,W,H);
  const ks=CH.ks;if(!ks.length){renderLegend(-1);return;}
  const R=visibleRange(),step=cw/CH.vis,bw=Math.max(1,Math.min(step*.72,18));
  const xi=i=>cw-(R.end-i-.5)*step; // 右对齐：最新一根贴近价格轴
  // 价格区间（含 MA，以免均线出界）+ 上下留白
  let lo=Infinity,hi=-Infinity,vmax=0;
  for(let i=R.start;i<R.end;i++){const k=ks[i];lo=Math.min(lo,k.low);hi=Math.max(hi,k.high);vmax=Math.max(vmax,k.volume||0);
    for(const n of [7,25,99]){const m=CH.ma[n][i];if(m!=null){lo=Math.min(lo,m);hi=Math.max(hi,m);}}}
  if(hi===lo){hi+=1;lo-=1;}
  const padP=(hi-lo)*.08;lo-=padP;hi+=padP;
  const y=p=>padT+priceH*(1-(p-lo)/(hi-lo));
  const yInv=py=>lo+(1-(py-padT)/priceH)*(hi-lo);
  const st=niceStep(hi-lo,6),dec=decimals(st);
  g.font='11px "Segoe UI",sans-serif';g.lineWidth=1;
  // 横向网格 + 价格刻度
  g.strokeStyle=KC.grid;g.fillStyle=KC.axis;g.textAlign='left';
  for(let p=Math.ceil(lo/st)*st;p<=hi;p+=st){const yy=Math.round(y(p))+.5;
    g.beginPath();g.moveTo(0,yy);g.lineTo(cw,yy);g.stroke();g.fillText(p.toFixed(dec),cw+8,yy+4);}
  // 纵向网格 + 时间刻度（约每 110px 一个）
  const every=Math.max(1,Math.round(110/step));g.textAlign='center';
  for(let i=R.end-1;i>=R.start;i--){if((R.end-1-i)%every)continue;const xx=Math.round(xi(i))+.5;
    g.beginPath();g.moveTo(xx,padT);g.lineTo(xx,volTop+volH);g.stroke();
    g.fillText(fmtKTime(ks[i].openTime,false),xx,H-8);}
  // 成交量区分隔线
  g.strokeStyle='#2b3139';g.beginPath();g.moveTo(0,volTop-5.5);g.lineTo(cw,volTop-5.5);g.stroke();
  // 成交量
  for(let i=R.start;i<R.end;i++){const k=ks[i],h=vmax>0?(k.volume||0)/vmax*volH:0;
    g.fillStyle=k.close>=k.open?KC.upVol:KC.dnVol;g.fillRect(xi(i)-bw/2,volTop+volH-h,bw,Math.max(h,0));}
  // 蜡烛
  for(let i=R.start;i<R.end;i++){
    const k=ks[i],x=Math.round(xi(i))+.5,up=k.close>=k.open,col=up?KC.up:KC.dn;
    g.strokeStyle=g.fillStyle=col;
    g.beginPath();g.moveTo(x,y(k.high));g.lineTo(x,y(k.low));g.stroke();
    const yo=y(k.open),yc=y(k.close);g.fillRect(x-bw/2,Math.min(yo,yc),bw,Math.max(1,Math.abs(yc-yo)));
  }
  // 均线
  for(const [n,col] of [[7,KC.ma7],[25,KC.ma25],[99,KC.ma99]]){
    g.strokeStyle=col;g.lineWidth=1.2;g.beginPath();let started=false;
    for(let i=R.start;i<R.end;i++){const m=CH.ma[n][i];if(m==null)continue;
      if(!started){g.moveTo(xi(i),y(m));started=true;}else g.lineTo(xi(i),y(m));}
    g.stroke();}
  g.lineWidth=1;
  // 进行中市场的开盘价参考线
  for(const mk of CH.markets){if(mk.open<lo||mk.open>hi)continue;const yy=Math.round(y(mk.open))+.5;
    g.strokeStyle=KC.mk;g.setLineDash([2,3]);g.beginPath();g.moveTo(0,yy);g.lineTo(cw,yy);g.stroke();g.setLineDash([]);
    const txt=mk.label+' '+t('k_mkopen')+' '+mk.open.toFixed(2);g.font='10px "Segoe UI",sans-serif';
    const tw=g.measureText(txt).width+8;g.fillStyle='rgba(58,142,246,.18)';g.fillRect(4,yy-15,tw,13);
    g.fillStyle=KC.mk;g.textAlign='left';g.fillText(txt,8,yy-5);g.font='11px "Segoe UI",sans-serif';}
  // 最新价线 + 右侧价格标签
  const last=ks[ks.length-1],lcol=last.close>=last.open?KC.up:KC.dn,ly=Math.round(y(last.close))+.5;
  if(ly>=padT&&ly<=padT+priceH){
    g.strokeStyle=lcol;g.setLineDash([4,3]);g.beginPath();g.moveTo(0,ly);g.lineTo(cw,ly);g.stroke();g.setLineDash([]);
    priceTag(g,cw,ly,last.close.toFixed(2),lcol,'#fff');}
  // 十字光标
  if(CH.hover>=0&&CH.hover>=R.start&&CH.hover<R.end){
    const hx=Math.round(xi(CH.hover))+.5;g.strokeStyle=KC.cross;g.setLineDash([4,4]);
    g.beginPath();g.moveTo(hx,padT);g.lineTo(hx,volTop+volH);g.stroke();
    if(CH.my>=padT&&CH.my<=padT+priceH){g.beginPath();g.moveTo(0,CH.my+.5);g.lineTo(cw,CH.my+.5);g.stroke();
      g.setLineDash([]);priceTag(g,cw,CH.my+.5,yInv(CH.my).toFixed(2),KC.label,KC.text);}
    g.setLineDash([]);
    const tt=fmtKTime(ks[CH.hover].openTime,true);g.font='11px "Segoe UI",sans-serif';const tw=g.measureText(tt).width+12;
    g.fillStyle=KC.label;g.fillRect(Math.min(Math.max(hx-tw/2,0),cw-tw),H-22,tw,18);
    g.fillStyle=KC.text;g.textAlign='center';g.fillText(tt,Math.min(Math.max(hx,tw/2),cw-tw/2),H-9);
  }
  renderLegend(CH.hover>=0?CH.hover:ks.length-1);
}
function priceTag(g,x,yy,txt,bg,fg){g.font='11px "Segoe UI",sans-serif';const w=g.measureText(txt).width+12;
  g.fillStyle=bg;g.fillRect(x+2,yy-9,w,18);g.fillStyle=fg;g.textAlign='left';g.fillText(txt,x+8,yy+4);}

function renderLegend(i){
  const box=$('k-legend');box.textContent='';const k=CH.ks[i];if(!k)return;
  const prev=i>0?CH.ks[i-1].close:k.open,chg=(k.close-prev)/prev*100,amp=(k.high-k.low)/prev*100,cls=k.close>=k.open?'kup':'kdn';
  const item=(label,val,c)=>{const s=document.createElement('span');s.textContent=label;const b=document.createElement('b');b.textContent=val;if(c)b.className=c;s.appendChild(b);box.appendChild(s);};
  item('',fmtKTime(k.openTime,true));
  item(t('k_open'),fp(k.open),cls);item(t('k_high'),fp(k.high),cls);item(t('k_low'),fp(k.low),cls);item(t('k_close'),fp(k.close),cls);
  item(t('k_chg'),(chg>=0?'+':'')+fp(chg)+'%',chg>=0?'kup':'kdn');item(t('k_amp'),fp(amp)+'%');
  item(t('k_vol'),fmtVol(k.volume||0));
  for(const [n,col] of [[7,KC.ma7],[25,KC.ma25],[99,KC.ma99]]){const m=CH.ma[n][i];
    const s=document.createElement('span');s.style.color=col;s.textContent='MA('+n+') '+(m==null?'--':fp(m));box.appendChild(s);}
}
function renderTicker(tk){
  if(!tk)return;const cls=tk.change_pct>=0?'kup':'kdn';
  const last=$('k-last');last.textContent=fp(tk.last);last.className='klast '+cls;
  const c=$('k-chg');c.textContent=(tk.change>=0?'+':'')+fp(tk.change)+'  '+(tk.change_pct>=0?'+':'')+fp(tk.change_pct)+'%';c.className='v '+cls;
  $('k-high').textContent=fp(tk.high);$('k-low').textContent=fp(tk.low);
  $('k-vol').textContent=fmtVol(tk.volume);$('k-qvol').textContent=fmtVol(tk.quote_volume);
}
function renderIvs(){document.querySelectorAll('#k-ivs .kiv').forEach(b=>{b.textContent=t('iv_'+b.dataset.iv);b.classList.toggle('active',b.dataset.iv===CH.iv);});}

async function refreshChart(){
  if(CH.busy)return;CH.busy=true;const iv=CH.iv;
  try{
    const r=await getJSON('api/klines?interval='+iv);
    if(iv!==CH.iv||!Array.isArray(r.klines))return; // 请求期间切换了周期，丢弃旧结果
    const grew=CH.ks.length&&r.klines.length&&r.klines[r.klines.length-1].openTime>CH.ks[CH.ks.length-1].openTime;
    if(grew&&CH.off>0)CH.off++; // 正在看历史时，新蜡烛到来保持视图不动
    CH.ks=r.klines;CH.markets=r.markets||[];
    for(const n of [7,25,99])CH.ma[n]=calcMA(CH.ks,n);
    CH.off=Math.min(CH.off,Math.max(0,CH.ks.length-CH.vis));
    renderTicker(r.ticker);drawChart();
  }catch(e){console.error(e);}finally{CH.busy=false;}
}
function setInterval_(iv){
  CH.iv=iv;CH.ks=[];CH.off=0;CH.hover=-1;CH.vis=iv==='1s'?150:120;
  try{localStorage.setItem('kiv',iv);}catch(e){}
  renderIvs();drawChart();refreshChart();startChartTimer();
}
function startChartTimer(){clearInterval(CH.timer);CH.timer=setInterval(()=>{if(currentTab==='overview'&&!document.hidden)refreshChart();},IV_REFRESH[CH.iv]);}
(function bindChart(){
  const cv=$('chart');
  document.querySelectorAll('#k-ivs .kiv').forEach(b=>b.onclick=()=>setInterval_(b.dataset.iv));
  const idxAt=mx=>{const G=chartGeom(),R=visibleRange(),step=G.cw/CH.vis;if(mx>G.cw)return -1;
    const i=R.end-1-Math.floor((G.cw-mx)/step);return i>=R.start&&i<R.end?i:-1;};
  const pos=e=>{const r=cv.getBoundingClientRect();return {x:e.clientX-r.left,y:e.clientY-r.top};};
  cv.addEventListener('pointermove',e=>{const p=pos(e);
    if(CH.drag){const step=chartGeom().cw/CH.vis;
      CH.off=Math.max(0,Math.min(CH.ks.length-Math.min(CH.vis,CH.ks.length),CH.drag.off+Math.round((p.x-CH.drag.x)/step)));}
    CH.hover=idxAt(p.x);CH.my=p.y;drawChart();});
  cv.addEventListener('pointerleave',()=>{CH.hover=-1;CH.drag=null;cv.classList.remove('drag');drawChart();});
  cv.addEventListener('pointerdown',e=>{CH.drag={x:pos(e).x,off:CH.off};cv.classList.add('drag');cv.setPointerCapture(e.pointerId);});
  cv.addEventListener('pointerup',()=>{CH.drag=null;cv.classList.remove('drag');});
  cv.addEventListener('dblclick',()=>{CH.off=0;CH.vis=CH.iv==='1s'?150:120;drawChart();});
  cv.addEventListener('wheel',e=>{e.preventDefault();if(!CH.ks.length)return;
    const f=e.deltaY>0?1.15:1/1.15;CH.vis=Math.round(Math.max(20,Math.min(CH.ks.length,CH.vis*f)));
    CH.off=Math.min(CH.off,Math.max(0,CH.ks.length-CH.vis));drawChart();},{passive:false});
  window.addEventListener('resize',()=>drawChart());
})();

// ---------- 玩家 ----------
let PLAYERS=[],currentDetail=0;
async function refreshPlayers(){try{PLAYERS=(await getJSON('api/players')).players;renderPlayers();}catch(e){console.error(e);}}
function renderPlayers(){
  const q=($('p-search').value||'').trim().toLowerCase();
  const rows=q?PLAYERS.filter(p=>String(p.id).includes(q)||(p.name||'').toLowerCase().includes(q)||(p.username||'').toLowerCase().includes(q)):PLAYERS;
  table('t-players',[
    {h:'th_id',v:p=>p.id,l:1},{h:'th_name',v:p=>p.name||'—',l:1},{h:'th_username',v:p=>p.username?'@'+p.username:'—',l:1},
    {h:'th_balance',v:p=>fmt(p.balance)},{h:'th_bets',v:p=>fmt(p.bet_count)},
    {h:'th_record',v:p=>p.won_count+' / '+p.lost_count+' / '+p.active_count},
    {h:'th_net',v:p=>sgn(p.net_pl),cls:p=>pnCls(p.net_pl)},{h:'th_staked',v:p=>fmt(p.total_staked)},
    {h:'th_joined',v:p=>p.created_at}
  ],rows,p=>showPlayerDetail(p.id));
}
function showPlayerDetail(id){
  switchTab('players');currentDetail=id;
  $('players-list').hidden=true;$('player-detail').hidden=false;
  $('pd-bal-msg').textContent='';resetConfirm();loadPlayerDetail();
}
function showPlayerList(){currentDetail=0;$('player-detail').hidden=true;$('players-list').hidden=false;}
let CURRENT_USER=null;
async function loadPlayerDetail(){
  if(!currentDetail)return;
  try{
    const r=await getJSON('api/players/'+currentDetail);const u=r.user;CURRENT_USER=u;
    $('pd-name').textContent=(u.name||u.id)+(u.username?' (@'+u.username+')':'')+' · ID '+u.id;
    $('pd-balance').textContent=fmt(u.balance);
    const net=$('pd-net');net.textContent=sgn(u.net_pl);net.className='v '+pnCls(u.net_pl);
    $('pd-record').textContent=u.won_count+' / '+u.lost_count+' / '+u.active_count;
    $('pd-staked').textContent=fmt(u.total_staked);
    $('pd-joined').textContent=u.created_at||'—';
    table('t-pbets',betCols(false),r.bets);
    table('t-pledger',ledgerCols(false),r.ledger);
  }catch(e){console.error(e);}
}
// 两步确认：点「调整」→ 出现「确认/取消」
function askAdjust(){
  const delta=parseInt($('pd-delta').value,10),note=$('pd-note').value.trim(),msg=$('pd-bal-msg');
  msg.style.color='var(--dn)';
  if(!delta){msg.textContent=t('bal_invalid');return;}
  if(!note){msg.textContent=t('bal_note');return;}
  msg.textContent='';
  const box=$('pd-confirm-box');box.textContent='';
  const q=document.createElement('span');q.className='hint';
  q.textContent=t('confirm_q').replace('{u}',CURRENT_USER?(CURRENT_USER.name||CURRENT_USER.id):currentDetail).replace('{d}',(delta>0?'+':'')+delta);
  const y=document.createElement('button');y.className='btn danger';y.textContent=t('yes');y.onclick=()=>applyBalance(delta,note);
  const n=document.createElement('button');n.className='btn';n.textContent=t('no');n.onclick=resetConfirm;
  box.append(q,y,n);
}
function resetConfirm(){const box=$('pd-confirm-box');box.textContent='';const b=document.createElement('button');b.className='btn';b.textContent=t('btn_apply');b.onclick=askAdjust;box.appendChild(b);}
async function applyBalance(delta,note){
  const msg=$('pd-bal-msg');resetConfirm();
  try{
    const resp=await fetch('api/players/'+currentDetail+'/balance',{method:'POST',credentials:'same-origin',
      headers:{'Content-Type':'application/json'},body:JSON.stringify({delta:delta,note:note})}).then(r=>r.json());
    if(resp.balance!==undefined){
      msg.textContent=t('bal_ok')+fmt(resp.balance);msg.style.color='var(--up)';
      $('pd-delta').value='';$('pd-note').value='';
      loadPlayerDetail();refreshPlayers();refreshOverview();
    }else{
      msg.style.color='var(--dn)';
      msg.textContent=resp.error==='insufficient_balance'?t('bal_insufficient'):(resp.error==='note_required'?t('bal_note'):'⚠️ '+(resp.error||'error'));
    }
  }catch(e){console.error(e);}
}

// ---------- 注单 / 报表 / 流水 ----------
function betCols(withUser){
  const c=[{h:'th_betid',v:o=>'#'+o.id,l:1}];
  if(withUser)c.push({h:'th_player',v:o=>o.user,l:1});
  return c.concat([
    {h:'th_side',v:o=>sideTxt(o.side),cls:o=>o.side==='up'?'pos':'neg'},
    {h:'th_amount',v:o=>fmt(o.amount)},{h:'th_locked',v:o=>o.price?fp(o.price):'—'},{h:'th_shares',v:o=>fp(o.shares,1)},
    {h:'th_status',v:o=>statusTxt(o.status)},
    {h:'th_payout',v:o=>o.status==='active'?'—':fmt(o.payout),cls:o=>o.status==='won'?'pos':''},
    {h:'th_round',v:o=>roundLabel(o)},{h:'th_group',v:o=>o.chat},{h:'th_time',v:o=>o.created_at}
  ]);
}
function ledgerCols(withUser){
  const c=[{h:'th_id',v:x=>'#'+x.id,l:1}];
  if(withUser)c.push({h:'th_player',v:x=>x.user,l:1});
  return c.concat([
    {h:'th_type',v:x=>t('tx_'+x.type)},
    {h:'th_amount',v:x=>sgn(x.amount),cls:x=>pnCls(x.amount)},
    {h:'th_after',v:x=>fmt(x.balance_after)},
    {h:'th_operator',v:x=>x.operator?x.operator:(x.type==='admin_adjust'?t('op_admin'):t('op_sys'))},
    {h:'th_note',v:x=>x.note||'',l:1},{h:'th_time',v:x=>x.created_at}
  ]);
}
const openPlayer=o=>showPlayerDetail(o.user_id);
async function refreshOrders(){try{table('t-orders',betCols(true),(await getJSON('api/orders')).orders,openPlayer);}catch(e){console.error(e);}}
async function refreshBets(){try{table('t-bets',betCols(true),(await getJSON('api/bets')).bets,openPlayer);}catch(e){console.error(e);}}
async function refreshLedger(){try{table('t-ledger',ledgerCols(true),(await getJSON('api/ledger')).ledger,openPlayer);}catch(e){console.error(e);}}
async function refreshReport(){
  try{
    const r=await getJSON('api/report');
    table('t-report',[
      {h:'th_round',v:m=>roundLabel(m),l:1},{h:'th_group',v:m=>m.chat,l:1},
      {h:'th_open',v:m=>fp(m.open)},{h:'th_close',v:m=>m.outcome?fp(m.close):'—'},{h:'th_result',v:m=>outTxt(m.outcome)},
      {h:'th_up',v:m=>fmt(m.real_up)},{h:'th_down',v:m=>fmt(m.real_down)},
      {h:'th_carry_in',v:m=>m.carry_in?fmt(m.carry_in):'—'},
      {h:'th_fee',v:m=>tagged(fmt(m.fee),m.booked?'':t('est'))},
      {h:'th_payout',v:m=>fmt(m.payouts)},
      {h:'th_carry_out',v:m=>m.carry_out?fmt(m.carry_out):'—'},
      {h:'th_pl',v:m=>tagged(sgn(m.platform_pl),m.booked?'':t('est')),cls:m=>pnCls(m.platform_pl)},
      {h:'th_settled',v:m=>m.settled_at}
    ],r.markets);
  }catch(e){console.error(e);}
}

// ---------- 规则与盘口 ----------
function renderRules(){
  if(!RULES)return;const R=RULES,kv=$('rules-kv');kv.textContent='';
  [['r_fee',R.fee_percent+'%'],['r_weight',R.pool_weight],['r_scale',R.price_signal_scale],
   ['r_range',fp(R.price_min)+' ~ '+fp(R.price_max)],['r_cutoff',R.bet_cutoff_sec+' '+t('sec')],
   ['r_bet',fmt(R.min_bet)+' ~ '+fmt(R.max_bet)],['r_seed',fmt(R.seed_amount)],
   ['r_interval',R.auto_interval_sec+' '+t('sec')],['r_signup',fmt(R.signup_bonus)],['r_daily',fmt(R.daily_bonus)]
  ].forEach(([k,v])=>{const d=document.createElement('div');const s=document.createElement('span');s.textContent=t(k)+'：';d.append(s,String(v));kv.appendChild(d);});
  const w=R.pool_weight;
  $('formula').textContent=lang==='en'
    ?'money  = UP stakes / (UP + DOWN stakes)        (0.5 when empty)\n'+
     'signal = 1 / (1 + e^(−'+R.price_signal_scale+' × (now − open) / open))\n'+
     'UP     = clamp('+w+' × money + '+fp(1-w)+' × signal, '+R.price_min+', '+R.price_max+')\n'+
     'DOWN   = clamp(1 − UP, '+R.price_min+', '+R.price_max+')\n'+
     'shares = stake / locked price'
    :'资金信号 money  = 涨方注金 / (涨方 + 跌方注金)        （空池时 0.5）\n'+
     '行情信号 signal = 1 / (1 + e^(−'+R.price_signal_scale+' × (现价 − 开盘价) / 开盘价))\n'+
     '涨价 UP        = 截断( '+w+' × money + '+fp(1-w)+' × signal , '+R.price_min+' , '+R.price_max+' )\n'+
     '跌价 DOWN      = 截断( 1 − UP , '+R.price_min+' , '+R.price_max+' )\n'+
     '份数 shares    = 注金 / 成交时锁定的价格';
  $('formula-notes').textContent=lang==='en'
    ?'• Prices move on every bet (money) and on every BTC tick (signal); the price is locked when the bet is confirmed.\n'+
     '• The price never changes who wins. Winners first get their stake back, then split the remaining pool by shares — a cheaper price means more shares, i.e. a bigger slice.\n'+
     '• The signal ignores time left: the same 0.1% lead is priced the same with 4 minutes or 4 seconds left. Use bet_cutoff_sec to stop late sniping.'
    :'• 每笔下注会改变资金信号，BTC 每次跳动会改变行情信号；下注确认那一刻的价格被锁定。\n'+
     '• 价格不影响谁输谁赢。赢家先拿回本金，剩余奖池按份数瓜分——成交价越低份数越多，分得越多。\n'+
     '• 行情信号不考虑剩余时间：领先 0.1% 在剩 4 分钟和剩 4 秒时价格一样，临近收盘下注性价比偏高，可用 bet_cutoff_sec 提前停止下注。';
  $('formula-notes').style.whiteSpace='pre-wrap';
  calc();
}
function calc(){
  if(!RULES)return;const R=RULES;
  const up=Math.max(0,+$('k-up').value||0),down=Math.max(0,+$('k-down').value||0),chg=(+$('k-chg').value||0)/100;
  const money=up+down>0?up/(up+down):0.5;
  const signal=1/(1+Math.exp(-R.price_signal_scale*chg));
  const raw=R.pool_weight*money+(1-R.pool_weight)*signal;
  const cl=p=>Math.min(R.price_max,Math.max(R.price_min,p));
  const pu=cl(raw),pd=cl(1-pu);
  $('calc-out').textContent=
    'money  = '+fp(money,4)+'\nsignal = '+fp(signal,4)+'\nraw    = '+R.pool_weight+'×'+fp(money,4)+' + '+fp(1-R.pool_weight)+'×'+fp(signal,4)+' = '+fp(raw,4)+
    '\nUP = '+fp(pu,4)+'   DOWN = '+fp(pd,4)+
    '\n'+(lang==='en'?'100 on UP → ':'押涨 100 → ')+fp(100/pu,1)+(lang==='en'?' shares;  100 on DOWN → ':' 份；押跌 100 → ')+fp(100/pd,1)+(lang==='en'?' shares':' 份');
}

// ---------- 框架 ----------
let currentTab='overview';
const REFRESH={overview:()=>{refreshOverview();refreshChart();renderIvs();},players:()=>{refreshPlayers();loadPlayerDetail();},
  orders:refreshOrders,bets:refreshBets,report:refreshReport,ledger:refreshLedger,rules:refreshOverview};
function switchTab(name){
  currentTab=name;
  document.querySelectorAll('.tab').forEach(el=>{el.hidden=el.id!=='tab-'+name;});
  document.querySelectorAll('#nav .btn').forEach(b=>b.classList.toggle('active',b.dataset.nav===name));
  REFRESH[name]();
}
document.querySelectorAll('#nav .btn').forEach(b=>b.onclick=()=>{if(b.dataset.nav==='players')showPlayerList();switchTab(b.dataset.nav);});
function applyStatic(){
  document.querySelectorAll('[data-i18n]').forEach(el=>{el.textContent=t(el.dataset.i18n);});
  document.querySelectorAll('[data-i18n-ph]').forEach(el=>{el.placeholder=t(el.dataset.i18nPh);});
  $('btn-zh').classList.toggle('active',lang==='zh');$('btn-en').classList.toggle('active',lang==='en');
  document.title=t('title').replace('🎲 ','');
}
function setLang(l){lang=l;try{localStorage.setItem('lang',l);}catch(e){}applyStatic();resetConfirm();REFRESH[currentTab]();}
async function logout(){await fetch('logout',{method:'POST',credentials:'same-origin',headers:{'Content-Type':'application/json'},body:'{}'});location.reload();}

applyStatic();resetConfirm();switchTab('overview');startChartTimer();
// 总览的表格/卡片 10 秒刷新；K 线由 startChartTimer 按周期单独刷新（1 秒周期每 2 秒一次）
setInterval(()=>{if(currentTab==='overview')refreshOverview();else REFRESH[currentTab]();},10000);
</script>
</body>
</html>`
