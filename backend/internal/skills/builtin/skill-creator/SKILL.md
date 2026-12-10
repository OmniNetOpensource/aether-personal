---
name: Skill Creator
description: Design, create, or refine reusable personal workflow skills via the skill tool—clarifying scope, trigger descriptions, step-by-step instructions, and quality checks.
---

# Skill Creator

Use this workflow whenever the user asks to create a new personal skill, turn a repeated workflow/template into a skill, or improve/debug an existing personal skill.

## 1. Confirm It Belongs in Skills (Not Memory)
- **Use `memory`** for personal facts, relationships, preferences, dates, and ongoing project context ("who / what").
- **Use `skill`** for repeatable **how-to workflows, output templates, checklists, or domain rubrics** that should activate on specific types of tasks ("how").
- Before creating a new skill, call `skill(command="list")` to check existing built-in and personal skills so you avoid duplicates or slug collisions. If the user wants to customize a built-in skill, read the built-in skill first, create a new personal skill with a distinct slug, and ask whether to disable the built-in one.

## 2. Gather Only the Essential Contract
Make sure four things are clear (infer from recent conversation context first; ask 1–2 brief questions only if genuinely ambiguous):
1. **Trigger scope**: Exact scenarios where this skill should activate—and where it should NOT activate.
2. **Inputs & prerequisites**: What information, files, links, or tools the workflow expects.
3. **Concrete procedure & format**: Exact steps, decision rules, structure/template, tone, and constraints.
4. **Quality bar / "done" check**: What mistakes to avoid and how to verify the output before replying.

## 3. Authoring High-Signal Skill Metadata & Body
Respect the system limits (`slug <= 64`, `name <= 80`, `description <= 300`, `content <= 16,000` chars) and keep instructions lean, imperative, and directly actionable:

- **Slug**: Short lowercase kebab-case identifier (e.g., `weekly-report`, `paper-reading`, `english-polish`).
- **Description (most critical field)**: This is the only text visible in `<available_skills>` before loading. Write 1–2 concrete sentences stating **what the skill produces** and **when to trigger it** (include distinguishing keywords and boundaries if similar skills exist). Avoid vague phrases like "helps with writing".
- **Content structure**:
  1. **When to use / Scope** (1–2 lines)
  2. **Workflow steps** (numbered, concrete actions—tell the agent *what to check and do*, not abstract philosophy)
  3. **Output structure / template** (provide a compact skeleton or formatting rules if output shape matters)
  4. **Guardrails & anti-patterns** (3–5 specific failure modes to avoid; explain *why* briefly when non-obvious)
  5. **Verification checklist** (final self-check before sending the result)
- **Security & hygiene**: Never put passwords, tokens, API keys, private credentials, or transient one-off task details inside a skill.

## 4. Save & Confirm
1. Save via `skill(command="create", ...)` (or `skill(command="update", ...)` when refining an existing personal skill).
2. Summarize concisely to the user:
   - The saved `slug` and `name`
   - When `aether` will automatically trigger it
   - The core steps/rules captured, and remind them they can view it anytime in the **Skills** menu, or ask in chat to edit, toggle, or delete it.
