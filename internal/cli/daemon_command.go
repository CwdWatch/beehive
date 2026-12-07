package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/csmoke66/beehive/internal/types"
)

type ParsedDaemonCommand struct {
	SocketPath  string
	JSON        bool
	Positionals []string
	Help        bool
}
type daemonResponse struct {
	Type    string          `json:"type"`
	ID      *string         `json:"id,omitempty"`
	Command string          `json:"command"`
	Success bool            `json:"success"`
	Data    json.RawMessage `json:"data,omitempty"`
	Error   *string         `json:"error,omitempty"`
}

func RunDaemonCommand(command string, args []string) error {
	parsed, err := ParseDaemonCommand(command, args)
	if err != nil {
		return err
	}
	if parsed.Help {
		return nil
	}
	client, err := ConnectDaemonClient(parsed.SocketPath)
	if err != nil {
		return err
	}
	defer client.Close()
	switch command {
	case "list":
		return runDaemonList(client, parsed.Positionals, parsed.JSON)
	case "sessions":
		return runDaemonSessions(client, parsed.Positionals, parsed.JSON)
	case "kill":
		return runDaemonKill(client, parsed.Positionals, parsed.JSON)
	case "rename":
		return runDaemonRename(client, parsed.Positionals, parsed.JSON)
	case "send":
		return runDaemonSend(client, parsed.Positionals, parsed.JSON)
	case "cron":
		return runDaemonCron(client, parsed.Positionals, parsed.JSON)
	default:
		return fmt.Errorf("Unknown daemon command: %s", command)
	}
}
func ParseDaemonCommand(command string, args []string) (ParsedDaemonCommand, error) {
	p := ParsedDaemonCommand{SocketPath: DefaultDaemonSocketPath()}
	passthrough := false
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if passthrough {
			p.Positionals = append(p.Positionals, arg)
			continue
		}
		if arg == "--" {
			if command == "cron" || command == "send" {
				p.Positionals = append(p.Positionals, arg)
			}
			passthrough = true
			continue
		}
		if arg == "--help" || arg == "-h" {
			p.Help = true
			return p, nil
		}
		if arg == "--socket" || arg == "--daemon-socket" {
			if i+1 >= len(args) {
				return p, fmt.Errorf("%s requires a value", arg)
			}
			i++
			p.SocketPath = NormalizeSocketPath(args[i])
			continue
		}
		if arg == "--json" {
			p.JSON = true
			continue
		}
		p.Positionals = append(p.Positionals, arg)
	}
	return p, nil
}
func decodeDaemonResponse(raw json.RawMessage) (daemonResponse, error) {
	var r daemonResponse
	if err := json.Unmarshal(raw, &r); err != nil {
		return r, err
	}
	if !r.Success {
		if r.Error == nil {
			return r, errors.New("")
		}
		return r, errors.New(*r.Error)
	}
	return r, nil
}
func daemonRequest(client *DaemonClient, body map[string]any) (daemonResponse, error) {
	raw, err := client.Request(body)
	if err != nil {
		return daemonResponse{}, err
	}
	return decodeDaemonResponse(raw)
}
func daemonCommand(kind string, fields map[string]any) map[string]any {
	m := map[string]any{"type": kind}
	for k, v := range fields {
		m[k] = v
	}
	return m
}
func printJSON(v any) {
	if raw, ok := v.(json.RawMessage); ok {
		normalized, err := types.NormalizeSerdeJSONValue(raw)
		if err != nil {
			fmt.Fprintln(os.Stderr, "Error:", err)
			return
		}
		var pretty bytes.Buffer
		if err := json.Indent(&pretty, types.LiteralSerdeJSONEscapes(normalized), "", "  "); err != nil {
			fmt.Fprintln(os.Stderr, "Error:", err)
			return
		}
		fmt.Println(pretty.String())
		return
	}
	b, e := json.MarshalIndent(v, "", "  ")
	if e != nil {
		fmt.Fprintln(os.Stderr, "Error:", e)
		return
	}
	fmt.Println(string(b))
}
func daemonData(r daemonResponse) any {
	if len(r.Data) == 0 {
		return nil
	}
	var v any
	if json.Unmarshal(r.Data, &v) != nil {
		return json.RawMessage(r.Data)
	}
	return v
}
func printDaemonResponse(r daemonResponse, jsonFlag bool) error {
	if len(r.Data) > 0 || jsonFlag {
		if len(r.Data) > 0 {
			var v any
			if json.Unmarshal(r.Data, &v) == nil {
				printJSON(v)
			} else {
				fmt.Println(string(r.Data))
			}
		} else {
			printJSON(map[string]any{"type": r.Type, "command": r.Command, "success": r.Success, "id": r.ID})
		}
		return nil
	}
	fmt.Println("ok")
	return nil
}
func runDaemonList(client *DaemonClient, args []string, jsonFlag bool) error {
	all := false
	for _, a := range args {
		if a == "-a" || a == "--all" {
			all = true
			continue
		}
		return fmt.Errorf("Unknown list option: %s", a)
	}
	r, e := daemonRequest(client, daemonCommand("list", map[string]any{"all": all}))
	if e != nil {
		return e
	}
	data := daemonData(r)
	if jsonFlag {
		if len(r.Data) == 0 {
			printJSON(nil)
		} else {
			printJSON(r.Data)
		}
		return nil
	}
	raw, ok := data.(map[string]any)
	if !ok {
		printJSON(data)
		return nil
	}
	sessions, ok := raw["sessions"].([]any)
	if !ok {
		printJSON(data)
		return nil
	}
	if len(sessions) == 0 {
		if all {
			fmt.Println("No agents.")
		} else {
			fmt.Println("No active agents.")
		}
		return nil
	}
	rows := make([]map[string]any, 0, len(sessions))
	for _, s := range sessions {
		if m, ok := s.(map[string]any); ok {
			rows = append(rows, m)
		}
	}
	fmt.Println(FormatSessionsTable(rows))
	return nil
}
func runDaemonSessions(client *DaemonClient, args []string, jsonFlag bool) error {
	all := false
	for _, a := range args {
		if a == "-a" || a == "--all" {
			all = true
			continue
		}
		return fmt.Errorf("Unknown sessions option: %s", a)
	}
	r, e := daemonRequest(client, daemonCommand("list", map[string]any{"all": all}))
	if e != nil {
		return e
	}
	data := daemonData(r)
	if jsonFlag {
		if len(r.Data) == 0 {
			printJSON(nil)
		} else {
			printJSON(r.Data)
		}
		return nil
	}
	raw, ok := data.(map[string]any)
	if !ok {
		printJSON(data)
		return nil
	}
	sessions, ok := raw["sessions"].([]any)
	if !ok {
		printJSON(data)
		return nil
	}
	if len(sessions) == 0 {
		if all {
			fmt.Println("No agents.")
		} else {
			fmt.Println("No active agents.")
		}
		return nil
	}
	if !IsSessionSummaryResponse(data) {
		printJSON(data)
		return nil
	}
	var tableData struct {
		Sessions []json.RawMessage `json:"sessions"`
	}
	if err := json.Unmarshal(r.Data, &tableData); err != nil {
		return err
	}
	rows := make([]map[string]any, 0, len(tableData.Sessions))
	for _, session := range tableData.Sessions {
		var row map[string]any
		decoder := json.NewDecoder(bytes.NewReader(session))
		decoder.UseNumber()
		if err := decoder.Decode(&row); err != nil {
			return err
		}
		rows = append(rows, row)
	}
	fmt.Println(FormatSessionsTableValues(rows, time.Now().UnixMilli()))
	return nil
}
func IsSessionSummaryResponse(data any) bool { _, ok := ValidatedSessionValues(data); return ok }
func requireSessionSelector(args []string) (string, error) {
	if len(args) == 0 {
		return "", errors.New("Missing agent id or name")
	}
	return args[0], nil
}
func runDaemonKill(client *DaemonClient, args []string, jsonFlag bool) error {
	id, e := requireSessionSelector(args)
	if e != nil {
		return e
	}
	r, e := daemonRequest(client, daemonCommand("kill", map[string]any{"activeSessionId": id}))
	if e != nil {
		return e
	}
	return printDaemonResponse(r, jsonFlag)
}
func runDaemonRename(client *DaemonClient, args []string, jsonFlag bool) error {
	id, e := requireSessionSelector(args)
	if e != nil {
		return e
	}
	name := strings.TrimSpace(strings.Join(args[1:], " "))
	if name == "" {
		return errors.New("Usage: beehive rename <agent> <name>")
	}
	r, e := daemonRequest(client, daemonCommand("rename", map[string]any{"activeSessionId": id, "name": name}))
	if e != nil {
		return e
	}
	data := daemonData(r)
	if jsonFlag {
		printJSON(data)
		return nil
	}
	if m, ok := data.(map[string]any); ok && LiveSessionSummary(m) {
		fmt.Printf("Renamed %s to %s\n", stringAt(m, "activeSessionId"), stringAt(m, "sessionName"))
		return nil
	}
	printJSON(data)
	return nil
}
func runDaemonSend(client *DaemonClient, args []string, jsonFlag bool) error {
	cmd, e := parseSendArgs(args)
	if e != nil {
		return e
	}
	r, e := daemonRequest(client, cmd)
	if e != nil {
		return e
	}
	data := daemonData(r)
	if jsonFlag {
		printJSON(data)
		return nil
	}
	m, _ := data.(map[string]any)
	target, _ := m["target"].(map[string]any)
	active := stringAt(target, "activeSessionId")
	if active == "" {
		fmt.Println("ok")
		return nil
	}
	label := stringAt(target, "sessionName")
	if label == "" {
		label = active
	}
	status := "Sent to "
	if stringAt(m, "deliveryStatus") == "queued" {
		status = "Queued for "
	}
	fmt.Println(status + label)
	return nil
}
func parseSendArgs(args []string) (map[string]any, error) {
	var from, delivery, target, explicit *string
	var msg []string
	parseOptions := true
	for i := 0; i < len(args); i++ {
		a := args[i]
		if parseOptions && a == "--" {
			parseOptions = false
			continue
		}
		if parseOptions && a == "--from" {
			if i+1 >= len(args) {
				return nil, errors.New("--from requires a session id or name")
			}
			i++
			v := args[i]
			from = &v
			continue
		}
		if parseOptions && a == "--steer" {
			v := "steer"
			delivery = &v
			continue
		}
		if parseOptions && a == "--follow-up" {
			v := "follow_up"
			delivery = &v
			continue
		}
		if parseOptions && a == "--message" {
			if target == nil {
				return nil, errors.New("--message must appear after the target session")
			}
			if i+1 >= len(args) {
				return nil, errors.New("--message requires message text")
			}
			i++
			v := args[i]
			explicit = &v
			parseOptions = false
			continue
		}
		if parseOptions && strings.HasPrefix(a, "--") {
			return nil, fmt.Errorf("Unknown option for send: %s (use -- before message text starting with --)", a)
		}
		if target == nil {
			v := a
			target = &v
			continue
		}
		msg = append(msg, a)
	}
	if explicit != nil && len(msg) > 0 {
		return nil, errors.New("Usage: beehive send [--from <agent>] <agent> [--message <message>|<message>]")
	}
	message := strings.TrimSpace(strings.Join(msg, " "))
	if explicit != nil {
		message = strings.TrimSpace(*explicit)
	}
	if target == nil || message == "" {
		return nil, errors.New("Usage: beehive send [--from <agent>] <agent> [--message <message>|<message>]")
	}
	fields := map[string]any{"targetActiveSessionId": *target, "message": message}
	if from != nil {
		fields["fromActiveSessionId"] = *from
	}
	if delivery != nil {
		fields["deliveryMode"] = *delivery
	}
	return daemonCommand("send_message", fields), nil
}
func runDaemonCron(client *DaemonClient, args []string, jsonFlag bool) error {
	sub := "list"
	if len(args) > 0 {
		sub = args[0]
	}
	switch sub {
	case "list":
		return runDaemonCronList(client, args, jsonFlag)
	case "add", "schedule":
		return runDaemonCronAdd(client, args, jsonFlag)
	case "cancel", "delete", "remove":
		return runDaemonCronCancel(client, args, jsonFlag)
	default:
		return fmt.Errorf("Unknown schedule command: %s", sub)
	}
}
func runDaemonCronList(client *DaemonClient, args []string, jsonFlag bool) error {
	inactive := false
	var selector string
	for _, a := range args[1:] {
		if a == "--all" || a == "-a" {
			inactive = true
			continue
		}
		if strings.HasPrefix(a, "-") {
			return fmt.Errorf("Unknown schedule list option: %s", a)
		}
		if selector != "" {
			return fmt.Errorf("Too many schedule list arguments")
		}
		selector = a
	}
	var active any
	if selector != "" {
		id, e := resolveLiveSessionSelector(client, selector)
		if e != nil {
			return e
		}
		active = id
	}
	fields := map[string]any{"includeInactive": inactive}
	if active != nil {
		fields["activeSessionId"] = active
	}
	r, e := daemonRequest(client, daemonCommand("cron_list", fields))
	if e != nil {
		return e
	}
	data := daemonData(r)
	if jsonFlag {
		printJSON(data)
		return nil
	}
	m, ok := data.(map[string]any)
	if !ok {
		printJSON(data)
		return nil
	}
	jobs, ok := m["jobs"].([]any)
	if !ok {
		printJSON(data)
		return nil
	}
	if len(jobs) == 0 {
		fmt.Println("No scheduled prompts.")
		return nil
	}
	for _, job := range jobs {
		fmt.Println(formatAgentCronJob(job))
	}
	return nil
}
func resolveLiveSessionSelector(client *DaemonClient, selector string) (string, error) {
	r, e := daemonRequest(client, daemonCommand("list", map[string]any{"all": false}))
	if e != nil {
		return "", e
	}
	m, ok := daemonData(r).(map[string]any)
	if !ok {
		return "", errors.New("Daemon returned an invalid list response")
	}
	sessions, ok := m["sessions"].([]any)
	if !ok {
		return "", errors.New("Daemon returned an invalid list response")
	}
	var exact, suffix []string
	for _, v := range sessions {
		session, ok := v.(map[string]any)
		if !ok {
			continue
		}
		active := stringAt(session, "activeSessionId")
		if active == "" {
			continue
		}
		sid := stringAt(session, "sessionId")
		name := stringAt(session, "sessionName")
		if active == selector || sid == selector || name == selector {
			exact = append(exact, active)
			continue
		}
		if MatchesSessionIDSuffix(active, selector) || MatchesSessionIDSuffix(sid, selector) {
			suffix = append(suffix, active)
		}
	}
	matches := suffix
	if len(exact) > 0 {
		matches = exact
	}
	switch len(matches) {
	case 1:
		return matches[0], nil
	case 0:
		return "", fmt.Errorf("Unknown active session: %s", selector)
	default:
		return "", fmt.Errorf("Ambiguous active session \"%s\"", selector)
	}
}
func runDaemonCronAdd(client *DaemonClient, args []string, jsonFlag bool) error {
	usage := "Usage: beehive schedule add <agent> <schedule> -- <message>"
	sep := -1
	for i, a := range args {
		if a == "--" {
			sep = i
			break
		}
	}
	if sep < 0 || sep < 2 || len(args) < 2 {
		return errors.New(usage)
	}
	id := args[1]
	schedule := strings.TrimSpace(strings.Join(args[2:sep], " "))
	message := strings.TrimSpace(strings.Join(args[sep+1:], " "))
	if schedule == "" || message == "" {
		return errors.New(usage)
	}
	r, e := daemonRequest(client, daemonCommand("cron_add", map[string]any{"activeSessionId": id, "schedule": schedule, "prompt": message}))
	if e != nil {
		return e
	}
	data := daemonData(r)
	if jsonFlag {
		printJSON(data)
		return nil
	}
	if id, next, ok := cronJobIDAndNextRun(data); ok {
		fmt.Printf("Scheduled %s next=%s\n", id, next)
	} else {
		fmt.Println("Scheduled prompt.")
	}
	return nil
}
func runDaemonCronCancel(client *DaemonClient, args []string, jsonFlag bool) error {
	if len(args) < 2 {
		return errors.New("Usage: beehive schedule cancel <job-id>")
	}
	r, e := daemonRequest(client, daemonCommand("cron_cancel", map[string]any{"jobId": args[1]}))
	if e != nil {
		return e
	}
	data := daemonData(r)
	if jsonFlag {
		printJSON(data)
		return nil
	}
	if id, _, ok := cronJobIDAndNextRun(data); ok {
		fmt.Printf("Cancelled %s\n", id)
	} else {
		fmt.Println("Cancelled cron job.")
	}
	return nil
}
func cronJobIDAndNextRun(data any) (string, string, bool) {
	m, ok := data.(map[string]any)
	if !ok {
		return "", "", false
	}
	job, ok := m["job"].(map[string]any)
	if !ok {
		return "", "", false
	}
	id := stringAt(job, "id")
	if id == "" {
		return "", "", false
	}
	next := stringAt(job, "nextRunAt")
	if next == "" {
		next = "-"
	}
	return id, next, true
}
func formatAgentCronJob(value any) string {
	job, ok := value.(map[string]any)
	if !ok {
		return fmt.Sprint(value)
	}
	id := stringAt(job, "id")
	status := stringAt(job, "status")
	label := ""
	if v := stringAt(job, "label"); v != "" {
		label = fmt.Sprintf(" label=\"%s\"", v)
	}
	next := cronDateTime(job["nextRunAt"])
	last := cronDateTime(job["lastRunAt"])
	skipped := ""
	if v, ok := job["lastSkippedAt"]; ok {
		skipped = " skipped=" + cronDateTime(v)
	}
	runCount := fmt.Sprint(job["runCount"])
	if _, ok := job["runCount"]; !ok {
		runCount = "0"
	}
	schedule, _ := job["schedule"].(map[string]any)
	expression := stringAt(schedule, "expression")
	prompt := strings.Join(strings.Fields(stringAt(job, "prompt")), " ")
	if len([]rune(prompt)) > 80 {
		prompt = string([]rune(prompt)[:80])
	}
	errorText := ""
	if v := stringAt(job, "lastError"); v != "" {
		errorText = " error=" + v
	}
	return fmt.Sprintf("%s %s%s next=%s last=%s%s runs=%s schedule=\"%s\" prompt=\"%s\"%s", id, status, label, next, last, skipped, runCount, expression, prompt, errorText)
}
func cronDateTime(v any) string {
	s, ok := v.(string)
	if !ok {
		return "-"
	}
	ms, ok := ParseISOMs(s)
	if !ok {
		return "-"
	}
	t := time.UnixMilli(ms).UTC()
	hour := t.Hour() % 12
	if hour == 0 {
		hour = 12
	}
	meridiem := "AM"
	if t.Hour() >= 12 {
		meridiem = "PM"
	}
	return fmt.Sprintf("%d/%d/%d, %d:%02d:%02d %s", int(t.Month()), t.Day(), t.Year(), hour, t.Minute(), t.Second(), meridiem)
}
func RunDaemonCommandCLI(command string, args []string) int {
	if err := RunDaemonCommand(command, args); err != nil {
		fmt.Fprintln(os.Stderr, "Error:", err)
		return 1
	}
	return 0
}
