// SPDX-License-Identifier: Apache-2.0

export function Card({ title }) {
  return <div>{title}</div>;
}

export const CardList = ({ items }) => items.map((i) => <Card title={i} />);

export function formatTitle(t) {
  return t.trim();
}
