// SPDX-License-Identifier: Apache-2.0

import React from "react";

/** Props for Button. */
export interface ButtonProps {
  label: string;
}

/** A clickable button. */
export function Button({ label }: ButtonProps) {
  return <button>{label}</button>;
}

export const IconButton = ({ label }: ButtonProps) => <Button label={label} />;

export const Themed = React.memo(Button);

export function useButton() {
  return null;
}

function Hidden() {
  return <div />;
}

export default function Page() {
  return <Button label="hi" />;
}
