// SPDX-License-Identifier: Apache-2.0
import { describe, expect, it } from 'vitest';
import { csvField, toCsv } from '../../src/csv.ts';

describe('CSV', () => {
  it('quotes a field with a comma, quote, or line break, and doubles its quotes', () => {
    expect(csvField('plain')).toBe('plain');
    expect(csvField('a,b')).toBe('"a,b"');
    expect(csvField('say "hi"')).toBe('"say ""hi"""');
    expect(csvField('two\nlines')).toBe('"two\nlines"');
  });

  it('puts a quote mark before anything a spreadsheet would run as a formula', () => {
    expect(['=1+1', '+1', '-1', '@SUM(A1)', '\tx', '\rx'].map(csvField)).toEqual([
      "'=1+1",
      "'+1",
      "'-1",
      "'@SUM(A1)",
      "'\tx",
      '"\'\rx"',
    ]);
    expect(csvField('=HYPERLINK("http://evil.example.com","x")')).toBe(
      '"\'=HYPERLINK(""http://evil.example.com"",""x"")"',
    );
  });

  it('writes an empty field for null and ends every row with CRLF', () => {
    expect(
      toCsv([
        ['id', 'seats'],
        ['org_1', 5],
        ['org_2', null],
      ]),
    ).toBe('id,seats\r\norg_1,5\r\norg_2,\r\n');
  });
});
