package compose

import (
	"errors"
	"reflect"
	"strconv"
	"strings"
	"testing"
)

func TestParseQuestions(t *testing.T) {
	tests := []struct {
		name string
		text string
		want Questions
	}{
		{
			name: "contract",
			text: "<questions>\n<intro>\"Active\" is not defined.</intro>\n" +
				"<question kind=\"single\">What makes a customer active?\n- placed an order\n- logged in\n</question>\n" +
				"<question kind=\"multi\">Which columns?\n- customer_id\n- email\n</question>\n" +
				"<question kind=\"text\">Any minimum order value?</question>\n</questions>",
			want: Questions{Intro: "\"Active\" is not defined.", Items: []Question{
				{Kind: KindSingle, Text: "What makes a customer active?", Options: []string{"placed an order", "logged in"}},
				{Kind: KindMulti, Text: "Which columns?", Options: []string{"customer_id", "email"}},
				{Kind: KindText, Text: "Any minimum order value?"},
			}},
		},
		{
			name: "lenient",
			text: "<questions>Two things are unclear.\n" +
				"<question>Which date?\n* event_date\n* created_at\n</question>" +
				"<question type='checkbox'>Group by?\n1. day\n2) week\n- [ ] month\n</question>" +
				"<question kind=multi>Free text after all</question>" +
				"<question kind=\"text\">Pick\n- a\n</question>" +
				"</questions>",
			want: Questions{Intro: "Two things are unclear.", Items: []Question{
				{Kind: KindSingle, Text: "Which date?", Options: []string{"event_date", "created_at"}},
				{Kind: KindMulti, Text: "Group by?", Options: []string{"day", "week", "month"}},
				{Kind: KindText, Text: "Free text after all"},
				{Kind: KindSingle, Text: "Pick", Options: []string{"a"}},
			}},
		},
		{
			name: "unterminated question runs to the next",
			text: "<questions><question kind=\"single\">A?\n- x\n- y\n<question kind=\"text\">B?</question></questions>",
			want: Questions{Items: []Question{
				{Kind: KindSingle, Text: "A?", Options: []string{"x", "y"}},
				{Kind: KindText, Text: "B?"},
			}},
		},
		{
			name: "intro only",
			text: "<questions><intro>Which table do you mean?</intro></questions>",
			want: Questions{Intro: "Which table do you mean?", Items: []Question{{Kind: KindText}}},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r, err := ParseReply(tt.text, allScopes)
			if err != nil {
				t.Fatal(err)
			}

			if r.Scope != ScopeQuestions || !reflect.DeepEqual(r.Questions, tt.want) {
				t.Errorf("got %v %+v\nwant %+v", r.Scope, r.Questions, tt.want)
			}
		})
	}
}

// The round's bounds: past them the extra questions and options are cut
// and the round says so; at the bound nothing is cut.
func TestQuestionBounds(t *testing.T) {
	round := func(questions, options int) string {
		var b strings.Builder

		b.WriteString("<questions>")

		for i := range questions {
			b.WriteString("<question>Q" + strconv.Itoa(i) + "?\n")

			for j := range options {
				b.WriteString("- o" + strconv.Itoa(j) + "\n")
			}

			b.WriteString("</question>")
		}

		b.WriteString("</questions>")

		return b.String()
	}

	for _, tt := range []struct {
		questions, options int
		cut                bool
	}{
		{MaxQuestions, MaxOptions, false},
		{MaxQuestions + 1, MaxOptions, true},
		{MaxQuestions, MaxOptions + 1, true},
	} {
		r, err := ParseReply(round(tt.questions, tt.options), allScopes)
		if err != nil {
			t.Fatal(err)
		}

		q := r.Questions
		if len(q.Items) != min(tt.questions, MaxQuestions) || len(q.Items[0].Options) != min(tt.options, MaxOptions) || q.Cut != tt.cut {
			t.Errorf("%d×%d: %d questions, %d options, cut %v", tt.questions, tt.options, len(q.Items), len(q.Items[0].Options), q.Cut)
		}
	}

	long := strings.Repeat("é", MaxQuestionRunes+10)

	r, err := ParseReply("<questions><intro>"+strings.Repeat("x", MaxIntroRunes+5)+"</intro><question>"+long+
		"\n- "+strings.Repeat("o", MaxOptionRunes+5)+"\n</question></questions>", allScopes)
	if err != nil {
		t.Fatal(err)
	}

	q := r.Questions
	if n := len([]rune(q.Intro)); n != MaxIntroRunes {
		t.Errorf("intro %d runes", n)
	}

	if n := len([]rune(q.Items[0].Text)); n != MaxQuestionRunes {
		t.Errorf("question %d runes", n)
	}

	if n := len([]rune(q.Items[0].Options[0])); n != MaxOptionRunes {
		t.Errorf("option %d runes", n)
	}
}

func TestQuestionPrecedence(t *testing.T) {
	const asks = "<questions><question>Which?\n- a\n- b\n</question></questions>"

	tests := []struct {
		name    string
		text    string
		allowed Scopes
		scope   Scope
		intro   string
		err     error
	}{
		{name: "edit wins", text: asks + "<insert_at_cursor>x</insert_at_cursor>", scope: ScopeInsert},
		{name: "questions win over an answer", text: "<answer>It counts users.</answer>" + asks, scope: ScopeQuestions},
		{name: "answer that asks", text: "<answer>Do you mean orders or sessions?</answer>", scope: ScopeQuestions, intro: "Do you mean orders or sessions?"},
		{name: "plain answer", text: "<answer>It counts users.</answer>", scope: ScopeAnswer},
		{name: "bare text that asks", text: "Which table holds the logins?\n", scope: ScopeQuestions, intro: "Which table holds the logins?"},
		{name: "bare text", text: "I cannot do that.", err: ErrNoEdit},
		{name: "empty questions", text: "<questions>\n</questions>", err: ErrNoEdit},
		{
			name: "questions not offered", text: "<answer>Orders or sessions?</answer>",
			allowed: allScopes &^ (1 << ScopeQuestions), scope: ScopeAnswer,
		},
		{name: "bare question not offered", text: "Orders?", allowed: allScopes &^ (1 << ScopeQuestions), err: ErrNoEdit},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			allowed := cmpOr(tt.allowed, allScopes)

			r, err := ParseReply(tt.text, allowed)
			if !errors.Is(err, tt.err) {
				t.Fatalf("err = %v, want %v", err, tt.err)
			}

			if err != nil {
				return
			}

			if r.Scope != tt.scope || (tt.intro != "" && r.Questions.Intro != tt.intro) {
				t.Errorf("got %v %+v", r.Scope, r.Questions)
			}
		})
	}
}

func cmpOr(a, b Scopes) Scopes {
	if a != 0 {
		return a
	}

	return b
}

func TestStreamAsking(t *testing.T) {
	var st Stream

	st.Write("<quest")
	st.Write("ions><question>")

	if st.Scope() != ScopeQuestions || st.Scope().Label() != "Asking" {
		t.Errorf("scope %v", st.Scope())
	}
}

func TestRespond(t *testing.T) {
	p, err := Build(Request{Doc: "SELECT 1", Instruction: "active users"})
	if err != nil {
		t.Fatal(err)
	}

	q := Questions{Items: []Question{
		{Kind: KindSingle, Text: "Active?", Options: []string{"ordered", "logged in"}},
		{Kind: KindMulti, Text: "Columns?", Options: []string{"id", "email", "country"}},
		{Kind: KindText, Text: "Minimum?"},
		{Kind: KindSingle, Text: "Unanswered?", Options: []string{"a"}},
	}}

	got, err := p.Respond(q, Responses{
		Items: []Response{
			{Choices: []int{1}, Comment: "in the app\nnot the site"},
			{Choices: []int{0, 2, 9}},
			{Text: "100"},
		},
		Note: "keep it simple",
	})
	if err != nil {
		t.Fatal(err)
	}

	want := "Answers to your questions. Make the change against the same query and markers as before.\n" +
		"Ask again with <questions> only if something essential is still unclear.\n" +
		"Allowed tags: <insert_at_cursor>, <replace_document>, <answer>, <questions>.\n\n" +
		"<answers>\n" +
		"1. Active?\nAnswer: logged in\nComment: in the app\n  not the site\n" +
		"2. Columns?\nAnswer: id; country\n" +
		"3. Minimum?\nAnswer: 100\n" +
		"4. Unanswered?\nAnswer: none given; use your judgment\n" +
		"Anything else: keep it simple\n" +
		"</answers>\n"
	if got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}

// Each field takes MaxResponseRunes, and the round MaxInstructionBytes of
// the user's text; a control sits just under each bound.
func TestRespondBounds(t *testing.T) {
	p, err := Build(Request{Doc: "SELECT 1", Instruction: "x"})
	if err != nil {
		t.Fatal(err)
	}

	q := Questions{Items: []Question{{Kind: KindText, Text: "A?"}, {Kind: KindText, Text: "B?"}}}
	at := strings.Repeat("é", MaxResponseRunes)

	for _, tt := range []struct {
		name string
		r    Responses
		err  error
	}{
		{"field at the bound", Responses{Items: []Response{{Text: at}}}, nil},
		{"field over", Responses{Items: []Response{{Text: at + "é"}}}, ErrLongResponse},
		{"comment over", Responses{Items: []Response{{Comment: at + "é"}}}, ErrLongResponse},
		{"note over", Responses{Note: at + "é"}, ErrLongResponse},
		{
			"round at the bound",
			Responses{Items: []Response{
				{Text: strings.Repeat("€", MaxResponseRunes), Comment: strings.Repeat("€", MaxResponseRunes)},
				{Text: strings.Repeat("€", (MaxInstructionBytes-12000)/3) + strings.Repeat("x", (MaxInstructionBytes-12000)%3)},
			}},
			nil,
		},
		{
			"round over",
			Responses{Items: []Response{
				{Text: strings.Repeat("€", MaxResponseRunes), Comment: strings.Repeat("€", MaxResponseRunes)},
				{Text: strings.Repeat("€", MaxResponseRunes)},
			}},
			ErrLongResponses,
		},
	} {
		if _, err := p.Respond(q, tt.r); !errors.Is(err, tt.err) {
			t.Errorf("%s: err = %v, want %v", tt.name, err, tt.err)
		}
	}
}
