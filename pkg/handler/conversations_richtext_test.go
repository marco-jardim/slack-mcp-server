package handler

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/slack-go/slack"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// appliedMessageValues renders message options the way the Slack client sends them.
func appliedMessageValues(t *testing.T, options []slack.MsgOption) (text string, blocks []map[string]any) {
	t.Helper()
	_, values, err := slack.UnsafeApplyMsgOptions("xoxp-test", "C111", "https://slack.test/api/", options...)
	require.NoError(t, err)
	if raw := values.Get("blocks"); raw != "" {
		require.NoError(t, json.Unmarshal([]byte(raw), &blocks))
	}
	return values.Get("text"), blocks
}

func TestUnitAddMessageSendsNativeRichTextLists(t *testing.T) {
	t.Setenv("SLACK_MCP_ADD_MESSAGE_TOOL", "true")
	t.Setenv("SLACK_MCP_ENABLED_TOOLS", "")
	ch := newMessageWriteTestHandler()

	parse := func(t *testing.T, args map[string]any) *addMessageParams {
		t.Helper()
		args["channel_id"] = "C111"
		params, err := ch.parseParamsToolAddMessage(context.Background(), newMessageWriteRequest(args))
		require.NoError(t, err)
		return params
	}

	t.Run("dash lines become a rich_text_list and the text stays as fallback", func(t *testing.T) {
		params := parse(t, map[string]any{"text": "Todo:\n- first\n- **second**"})
		options, err := buildAddMessageContentOptions(params)
		require.NoError(t, err)

		text, blocks := appliedMessageValues(t, options)
		assert.Equal(t, "Todo:\n\u2022 first\n\u2022 *second*", text)
		require.Len(t, blocks, 1)
		assert.Equal(t, "rich_text", blocks[0]["type"])
		elements, _ := blocks[0]["elements"].([]any)
		require.Len(t, elements, 2)
		section, _ := elements[0].(map[string]any)
		assert.Equal(t, "rich_text_section", section["type"])
		list, _ := elements[1].(map[string]any)
		assert.Equal(t, "rich_text_list", list["type"])
		assert.Equal(t, "bullet", list["style"])
		items, _ := list["elements"].([]any)
		assert.Len(t, items, 2)
	})

	t.Run("numbered lines become an ordered list", func(t *testing.T) {
		params := parse(t, map[string]any{"text": "1. a\n2. b", "content_type": "text/plain"})
		options, err := buildAddMessageContentOptions(params)
		require.NoError(t, err)
		_, blocks := appliedMessageValues(t, options)
		require.Len(t, blocks, 1)
		elements, _ := blocks[0]["elements"].([]any)
		require.Len(t, elements, 1)
		list, _ := elements[0].(map[string]any)
		assert.Equal(t, "ordered", list["style"])
	})

	t.Run("caller blocks win over the conversion", func(t *testing.T) {
		params := parse(t, map[string]any{"text": "- a\n- b", "blocks": `[{"type":"divider"}]`})
		assert.Nil(t, params.richBlocks)
		options, err := buildAddMessageContentOptions(params)
		require.NoError(t, err)
		text, blocks := appliedMessageValues(t, options)
		assert.Equal(t, "\u2022 a\n\u2022 b", text)
		require.Len(t, blocks, 1)
		assert.Equal(t, "divider", blocks[0]["type"])
	})

	t.Run("single-line and unstructured text stay plain mrkdwn", func(t *testing.T) {
		for _, in := range []string{"- just one line", "hello **world**", "two\nplain lines"} {
			params := parse(t, map[string]any{"text": in})
			assert.Nil(t, params.richBlocks, in)
			options, err := buildAddMessageContentOptions(params)
			require.NoError(t, err)
			text, blocks := appliedMessageValues(t, options)
			assert.Equal(t, params.text, text, in)
			assert.Empty(t, blocks, in)
		}
	})

	t.Run("unknown content type is rejected", func(t *testing.T) {
		_, err := buildAddMessageContentOptions(&addMessageParams{text: "x", contentType: "text/html"})
		require.Error(t, err)
	})
}

func TestUnitUpdateMessageSendsNativeRichTextLists(t *testing.T) {
	t.Setenv("SLACK_MCP_ADD_MESSAGE_TOOL", "true")
	t.Setenv("SLACK_MCP_ENABLED_TOOLS", "")
	ch := newMessageWriteTestHandler()

	params, err := ch.parseParamsToolUpdateMessage(context.Background(), newMessageWriteRequest(map[string]any{
		"channel_id": "C111",
		"ts":         "1700000000.000100",
		"text":       "Status\n- done\n  - sub item\n- open",
	}))
	require.NoError(t, err)
	require.NotEmpty(t, params.richBlocks)

	options, err := ch.buildUpdateMessageOptions(params)
	require.NoError(t, err)
	text, blocks := appliedMessageValues(t, options)
	assert.Equal(t, "Status\n\u2022 done\n  \u2022 sub item\n\u2022 open", text)
	require.Len(t, blocks, 1)
	assert.Equal(t, "rich_text", blocks[0]["type"])
	elements, _ := blocks[0]["elements"].([]any)
	var indents []float64
	for _, e := range elements {
		el, _ := e.(map[string]any)
		if el["type"] == "rich_text_list" {
			indent, _ := el["indent"].(float64)
			indents = append(indents, indent)
		}
	}
	assert.Equal(t, []float64{0, 1, 0}, indents)

	t.Run("blocks win on update too", func(t *testing.T) {
		withBlocks, err := ch.parseParamsToolUpdateMessage(context.Background(), newMessageWriteRequest(map[string]any{
			"channel_id": "C111",
			"ts":         "1700000000.000100",
			"text":       "- a\n- b",
			"blocks":     `[{"type":"divider"}]`,
		}))
		require.NoError(t, err)
		assert.Nil(t, withBlocks.richBlocks)
	})
}
