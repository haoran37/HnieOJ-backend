package main

func welcomeRoutes(add registrar) {
	add("GET /api/me/welcome", student, func(q *request) (any, error) {
		cfg := q.Context().Value(siteConfigKey{}).(config)
		if !cfg.WelcomeEnabled || q.contestMode > 0 {
			return object{}, nil
		}
		pending, err := q.pendingWelcome()
		if err != nil || !pending {
			return object{}, err
		}
		return object{"title": "欢迎使用 HnieOJ", "body": cfg.WelcomeBody, "required": cfg.WelcomeRequired}, nil
	})
	add("PUT /api/me/welcome/read", student, func(q *request) (any, error) {
		_, err := q.db.Exec("UPDATE welcome_announcements SET read_at=unixepoch() WHERE uid=? AND read_at=0", q.user.ID)
		return nil, err
	})
}

func (q *request) pendingWelcome() (bool, error) {
	var pending bool
	err := q.db.QueryRow("SELECT EXISTS(SELECT 1 FROM welcome_announcements WHERE uid=? AND read_at=0)", q.user.ID).Scan(&pending)
	return pending, err
}

func (q *request) requireWelcome() error {
	cfg := q.Context().Value(siteConfigKey{}).(config)
	if !cfg.WelcomeEnabled || !cfg.WelcomeRequired {
		return nil
	}
	pending, err := q.pendingWelcome()
	if err != nil {
		return err
	}
	if pending {
		return problemError{409, "请先确认欢迎公告"}
	}
	return nil
}
