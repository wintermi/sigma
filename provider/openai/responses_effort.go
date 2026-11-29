// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package openai

import (
	"slices"

	"github.com/wintermi/sigma"
)

// configurationUpdateRequestEffort is the fixed reasoning.effort sent when
// configuration_update items carry the requested effort.
const configurationUpdateRequestEffort = "medium"

// effortSlot is the input position before an earlier turn of the model,
// where a configuration_update item with the effort it ran with may go.
type effortSlot struct {
	at     int
	effort string
}

func slotEfforts(slots []effortSlot) []string {
	efforts := make([]string, len(slots))
	for i, slot := range slots {
		efforts[i] = slot.effort
	}
	return efforts
}

// effortPlan says which effort slots receive a configuration_update item,
// the effort of the item that follows the input, if any, and the top-level
// reasoning.effort, which is empty when the request carries no effort.
type effortPlan struct {
	history       []bool
	trailing      string
	requestEffort string
}

// planEffortUpdates plans the configuration_update items for the efforts of
// earlier turns, in order, and the requested effort, which is empty when no
// effort is requested or the model takes no effort items. Each earlier turn is preceded by its effort and
// the requested effort follows the conversation, so the input grows as a
// stable prefix and a change of thinking level keeps the prompt cache.
//
// Most APIs send every effort as an item with a fixed medium reasoning.effort.
// On the Codex backend, medium with a later higher update can reason less than
// the same effort sent as reasoning.effort, so a request that carries an
// effort sends the conversation's first effort as reasoning.effort and only
// later changes as items.
func planEffortUpdates(api sigma.API, history []string, requested string) effortPlan {
	plan := effortPlan{history: make([]bool, len(history))}
	// Each item sets the effort from its position on, so without a requested
	// effort none is sent and the reply runs at the provider default rather
	// than the last recorded effort.
	if requested == "" {
		return plan
	}
	if api != sigma.APIOpenAICodexResponses {
		for i := range plan.history {
			plan.history[i] = true
		}
		plan.trailing = requested
		plan.requestEffort = configurationUpdateRequestEffort
		return plan
	}
	sequence := append(slices.Clip(history), requested)
	plan.requestEffort = sequence[0]
	for i := 1; i < len(sequence); i++ {
		changed := sequence[i] != sequence[i-1]
		if i < len(history) {
			plan.history[i] = changed
		} else if changed {
			plan.trailing = requested
		}
	}
	return plan
}

// withEffortUpdates inserts the planned configuration_update items into items.
func withEffortUpdates(items []map[string]any, slots []effortSlot, plan effortPlan) []map[string]any {
	out := make([]map[string]any, 0, len(items)+len(slots)+1)
	next := 0
	for i, slot := range slots {
		out = append(out, items[next:slot.at]...)
		next = slot.at
		if plan.history[i] {
			out = append(out, configurationUpdateItem(slot.effort))
		}
	}
	out = append(out, items[next:]...)
	if plan.trailing != "" {
		out = append(out, configurationUpdateItem(plan.trailing))
	}
	return out
}

// responsesConfigurationUpdateEffort returns the effort to send as a
// configuration_update item, or "" to send it as reasoning.effort.
func responsesConfigurationUpdateEffort(model sigma.Model, opts sigma.Options) string {
	if model.OpenAIResponsesCompat == nil || !model.OpenAIResponsesCompat.SupportsMidConversationEffort {
		return ""
	}
	if requestedReasoningLevel(opts) == sigma.ThinkingLevelOff {
		return explicitOffEffort(model, opts, "none")
	}
	return reasoningEffort(model, opts)
}

// configurationUpdateItem carries a reasoning effort as an input item.
func configurationUpdateItem(effort string) map[string]any {
	return map[string]any{providerToolOptionTypeKey: "configuration_update", "reasoning": map[string]any{"effort": effort}}
}
