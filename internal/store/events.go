package store

import (
	"database/sql"
	"errors"
)

// CalendarEvent is an entry of the calendar. A private one is seen by its owner only.
type CalendarEvent struct {
	ID       int64
	UserID   int64
	Author   string
	Title    string
	Place    string
	Details  string
	Starts   Time
	Private  Bool
	Created  Time
	Reminded int64 // number of users who will be reminded
	Minutes  int64 // when the reader will be reminded, or -1
}

const eventsSQL = `SELECT e.event_id, e.user_id, ` + author + `, e.title, e.place, e.details, e.starts_at, e.private, e.created_at,
	(SELECT COUNT(*) FROM event_reminders r WHERE r.event_id = e.event_id),
	COALESCE((SELECT r.minutes FROM event_reminders r WHERE r.event_id = e.event_id AND r.user_id = ?), -1)
	FROM events e JOIN users u ON u.user_id = e.user_id WHERE (e.private = 0 OR e.user_id = ?) `

// Events lists the events that begin from one moment up to another, in the
// order in which they begin. Moment 0 as the end stands for all.
func (d *DB) Events(user int64, from, to Time) ([]CalendarEvent, error) {
	if to == 0 {
		return list[CalendarEvent](d, eventsSQL+"AND e.starts_at >= ? ORDER BY e.starts_at, e.event_id", user, user, from)
	}
	return list[CalendarEvent](d, eventsSQL+"AND e.starts_at >= ? AND e.starts_at < ? ORDER BY e.starts_at, e.event_id", user, user, from, to)
}

// CalendarEvent returns an event if the user may see it.
func (d *DB) CalendarEvent(user, id int64) (*CalendarEvent, error) {
	e, err := one[CalendarEvent](d, eventsSQL+"AND e.event_id = ?", user, user, id)
	return &e, err
}

// MaxEvents is the number of coming events that one user can enter.
const MaxEvents = 100

// SaveEvent stores an event with the reminder of the user who saves it, none if
// minutes is negative; ID 0 creates one. When an event moves, so do all its
// reminders.
func (d *DB) SaveEvent(by int64, e CalendarEvent, minutes int64) (int64, error) {
	if e.ID == 0 && d.count("SELECT COUNT(*) FROM events WHERE user_id = ? AND starts_at > ?", e.UserID, Now()) >= MaxEvents {
		return 0, errors.New("You have too many events in the calendar")
	}
	err := d.tx(func(t *sql.Tx) (err error) {
		if e.ID == 0 {
			e.ID, err = d.insertOn(t, "INSERT INTO events (user_id, title, place, details, starts_at, private, created_at) VALUES (?, ?, ?, ?, ?, ?, ?)",
				e.UserID, e.Title, e.Place, e.Details, e.Starts, e.Private, Now())
			if err != nil {
				return err
			}
			return d.remind(t, &e, by, minutes)
		}
		if _, err := d.execOn(t, "UPDATE events SET title = ?, place = ?, details = ?, starts_at = ?, private = ? WHERE event_id = ?",
			e.Title, e.Place, e.Details, e.Starts, e.Private, e.ID); err != nil {
			return err
		}
		if err := d.remind(t, &e, by, minutes); err != nil {
			return err
		}
		if e.Private.On() {
			if _, err := d.execOn(t, "DELETE FROM event_reminders WHERE event_id = ? AND user_id <> ?", e.ID, e.UserID); err != nil {
				return err
			}
		}
		rows, err := t.Query(d.rebind("SELECT user_id, minutes, remind_at FROM event_reminders WHERE event_id = ?"), e.ID)
		if err != nil {
			return err
		}
		defer rows.Close()
		moved := map[int64]int64{}
		for rows.Next() {
			var user, minutes int64
			var at Time
			if err := rows.Scan(&user, &minutes, &at); err != nil {
				return err
			}
			if at != e.Starts-Time(minutes*60) {
				moved[user] = minutes
			}
		}
		if err := errors.Join(rows.Err(), rows.Close()); err != nil {
			return err
		}
		for user, minutes := range moved {
			if err := d.remind(t, &e, user, minutes); err != nil {
				return err
			}
		}
		return nil
	})
	return e.ID, err
}

// remind sets the reminder of a user, or removes it for a negative number of
// minutes. A reminder that stays as it was is not sent again.
func (d *DB) remind(x execer, e *CalendarEvent, user, minutes int64) error {
	if minutes < 0 {
		_, err := d.execOn(x, "DELETE FROM event_reminders WHERE event_id = ? AND user_id = ?", e.ID, user)
		return err
	}
	at := e.Starts - Time(minutes*60)
	_, err := d.execOn(x, `INSERT INTO event_reminders (event_id, user_id, minutes, remind_at) VALUES (?, ?, ?, ?)
		ON CONFLICT (event_id, user_id) DO UPDATE SET minutes = excluded.minutes, remind_at = excluded.remind_at, sent = 0
		WHERE excluded.remind_at <> event_reminders.remind_at`, e.ID, user, minutes, at)
	return err
}

// Remind sets the reminder of a user some minutes before an event, or removes
// it for a negative number.
func (d *DB) Remind(user int64, e *CalendarEvent, minutes int64) error {
	return d.remind(d.sql, e, user, minutes)
}

// DeleteEvent removes an event with its reminders.
func (d *DB) DeleteEvent(id int64) error {
	return d.tx(func(t *sql.Tx) error {
		if _, err := d.execOn(t, "DELETE FROM event_reminders WHERE event_id = ?", id); err != nil {
			return err
		}
		_, err := d.execOn(t, "DELETE FROM events WHERE event_id = ?", id)
		return err
	})
}

// Due is a reminder whose time has come.
type Due struct {
	User int64
	CalendarEvent
}

// DueReminders returns the reminders whose time has come, and marks them as
// sent, so that nobody gets one twice.
func (d *DB) DueReminders() ([]Due, error) {
	type key struct{ Event, User int64 }
	l, err := list[key](d, "SELECT event_id, user_id FROM event_reminders WHERE sent = 0 AND remind_at <= ? ORDER BY remind_at", Now())
	var out []Due
	for _, k := range l {
		n, err := d.exec("UPDATE event_reminders SET sent = 1 WHERE event_id = ? AND user_id = ? AND sent = 0", k.Event, k.User)
		if err != nil {
			return out, err
		}
		if n == 0 {
			continue
		}
		if e, err := d.CalendarEvent(k.User, k.Event); err == nil {
			out = append(out, Due{k.User, *e})
		}
	}
	return out, err
}
