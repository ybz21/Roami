package accounting

import (
	"database/sql"
	"time"
)

type DailyAllowance struct {
	Currency   string   `json:"currency"`
	Limit      *float64 `json:"limit"`
	Remaining  *float64 `json:"remaining,omitempty"`
	ResetsAt   int64    `json:"resetsAt"`
	ObservedAt string   `json:"observedAt"`
}

func (l *Ledger) DailyAllowance() (DailyAllowance, error) {
	var result DailyAllowance
	err := l.db.Tx(func(tx *sql.Tx) error {
		config, err := configuration(tx)
		if err != nil {
			return err
		}
		zone, err := time.LoadLocation(config.Timezone)
		if err != nil {
			return err
		}
		now := l.now().In(zone)
		year, month, day := now.Date()
		reset := time.Date(year, month, day+1, 0, 0, 0, 0, zone)
		result = DailyAllowance{Currency: config.Currency, Limit: config.DailyLimit, ResetsAt: reset.Unix(), ObservedAt: now.UTC().Format(time.RFC3339)}
		if config.DailyLimit == nil {
			return nil
		}
		var spent, unresolved int64
		err = tx.QueryRow(`SELECT COALESCE(SUM(cost_nano),0),COALESCE(SUM(pending+unknown),0)
			FROM `+usageTotalsSQL+` WHERE day=?`, now.Format("2006-01-02")).Scan(&spent, &unresolved)
		if err == nil && unresolved == 0 {
			left := float64(max(0, nanoAmount(*config.DailyLimit)-spent)) / 1e9
			result.Remaining = &left
		}
		return err
	})
	return result, err
}
