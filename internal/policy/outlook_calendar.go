package policy

import "fmt"

// The actions of the outlook-calendar connector (EG0094); an op names one in
// its path.
const (
	OutlookCalendars    = "calendars"
	OutlookEventCreate  = "event_create"
	OutlookEventDelete  = "event_delete"
	outlookCalendarConn = "outlook-calendar"
)

// outlookDeleteParams are the only params an event_delete op may declare: it
// finds the event by egw's key property, never by an event id.
var outlookDeleteParams = map[string]bool{"env": true, "calendar_id": true, "calendar_name": true, "key": true}

// checkOutlookCalendar is the load-time shape check of an outlook-calendar op:
// a known action; event_create and event_delete need a required, patterned
// string key; event_delete declares nothing that could name another event.
func checkOutlookCalendar(id string, op *Operation) error {
	if op.Connector != outlookCalendarConn {
		return nil
	}
	switch op.Path {
	case OutlookCalendars:
		return nil
	case OutlookEventCreate, OutlookEventDelete:
	default:
		return fmt.Errorf("operation %s: unknown outlook-calendar action %q (path must be %s, %s or %s)",
			id, op.Path, OutlookCalendars, OutlookEventCreate, OutlookEventDelete)
	}
	if def, ok := op.Params["key"]; !ok || !def.Required || def.Type != "string" || def.Pattern == "" {
		return fmt.Errorf("operation %s: outlook-calendar %s needs a required string param key with a pattern", id, op.Path)
	}
	if op.Path == OutlookEventDelete {
		for name := range op.Params {
			if !outlookDeleteParams[name] {
				return fmt.Errorf("operation %s: outlook-calendar event_delete may declare only env, calendar_id, calendar_name and key (not %s)", id, name)
			}
		}
	}
	return nil
}
