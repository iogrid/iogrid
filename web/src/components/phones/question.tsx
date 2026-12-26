"use client";

import * as React from "react";

import { Button, Sheet } from "@/design";

interface Props {
  open: boolean;
  title: string;
  yes: string;
  no: string;
  onYes(): void;
  onClose(): void;
  children: React.ReactNode;
}

/** Asked before something goes that he may want to keep. The safe answer is the full button. */
export const Question = ({ open, title, yes, no, onYes, onClose, children }: Props) => (
  <Sheet open={open} title={title} onClose={onClose}>
    <p>{children}</p>
    <div className="row" style={{ marginTop: 22 }}>
      <Button onClick={onClose}>{no}</Button>
      <Button
        look="line"
        onClick={() => {
          onClose();
          onYes();
        }}
      >
        {yes}
      </Button>
    </div>
  </Sheet>
);
