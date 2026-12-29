package sbctl

func (c *Control) RefreshSubscription(user string) {
	c.RefreshSubscriptionsBatch([]string{user})
}

func (c *Control) RefreshSubscriptionsBatch(users []string) {
	if len(users) == 0 {
		return
	}
	rawTotals, totalsErr := loadManagedUserTotals(c.Settings.TrafficDB)
	var failedUsers []string
	err := Attempt(func() {
		unlock := c.Public.Lock()
		defer unlock()
		batch := c.Public.NewIndexBatch()
		transaction(c.Settings.ControlDB, true, func(d *DB) {
			sharedCtx := loadPublishSharedContext(d)
			var baselines map[string]userQuotaBaseline
			if totalsErr == nil {
				baselines = loadUserQuotaBaselines(d, "")
			}
			for _, user := range users {
				u := d.One("SELECT u.*,s.* FROM users u JOIN subscriptions s ON s.user_id=u.id WHERE u.id=? AND u.status<>'disabled'", user)
				if u == nil {
					continue
				}
				var usage map[string]UserQuotaView
				if totalsErr == nil {
					mgmt := d.One("SELECT expires_at,quota_limit_bytes FROM user_management WHERE user_id=?", user)
					usage = map[string]UserQuotaView{user: computeUserQuotaView(rawTotals[user], baselines[user], str(mgmt["quota_limit_bytes"]))}
				}
				d.Exec("SAVEPOINT refresh_sub_user")
				if pubErr := Attempt(func() {
					if stage := c.publishUserWithBatchContext(d, u, batch, sharedCtx, nil, usage); stage != nil {
						stage()
					}
				}); pubErr != nil {
					d.Exec("ROLLBACK TO refresh_sub_user")
					failedUsers = append(failedUsers, user)
				}
				d.Exec("RELEASE refresh_sub_user")
			}
			batch.Commit()
		})
	})
	if err != nil {
		failedUsers = users
	}
	if len(failedUsers) > 0 {
		transaction(c.Settings.ControlDB, true, func(d *DB) {
			for _, user := range failedUsers {
				alert(d, "subscription:"+user, "订阅更新待重试", "授权意图已保存，订阅更新失败；旧内容可能仍可读取，节点撤销独立执行", "high", nil)
			}
		})
	}
}

func (c *Control) refreshAffectedUsers(affected []string) {
	if len(affected) > 0 {
		if len(affected) <= 10 {
			for _, uid := range affected {
				c.hub().invalidatePublish(uid)
			}
			c.RefreshSubscriptionsBatch(affected)
		} else {
			c.hub().invalidatePublish("")
		}
	}
	c.hub().NotifyWork()
}
