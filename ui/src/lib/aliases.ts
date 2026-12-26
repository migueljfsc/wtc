import type { components } from "../api/schema";

type Alias = components["schemas"]["Alias"];
type Rule = components["schemas"]["Rule"];

const ruleFor = (a: Alias): Rule => ({ match: { source: a.source, repo: a.repo }, set: { service: a.service } });

/** Puts a rule for each alias in front, where it wins over the general ones. */
export function withAliasRules(rules: Rule[], aliases: Alias[]): Rule[] {
  return aliases.length === 0 ? rules : [...aliases.map(ruleFor), ...rules];
}

/** The rule as a line for the config file. */
export function aliasRuleText(a: Alias): string {
  return `- { match: { source: ${JSON.stringify(a.source)}, repo: ${JSON.stringify(a.repo)} }, set: { service: ${JSON.stringify(a.service)} } }`;
}
