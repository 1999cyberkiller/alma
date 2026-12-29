import XCTest
@testable import Alma

final class DelimitedSheetTests: XCTestCase {
    func testQuotedDelimiterAndLineBreaks() {
        let table = DelimitedSheet("\u{FEFF}地区,费用,说明\r\n京都,\"15,000\",\"a\"\"b\r\nc\"\r\n", separator: ",")
        XCTAssertEqual(table.rows, [["地区", "费用", "说明"], ["京都", "15,000", "a\"b\r\nc"]])
        XCTAssertEqual(table.columns, 3)
        XCTAssertFalse(table.clipped)
    }

    func testRaggedRowsAndEmptyFields() {
        XCTAssertEqual(DelimitedSheet.separator(forExtension: "TsV"), "\t")
        XCTAssertNil(DelimitedSheet.separator(forExtension: "txt"))
        let sheet = DelimitedSheet("one\n\t\"A\tB\"\t\n\"\"", separator: "\t")
        XCTAssertEqual(sheet.rows, [["one"], ["", "A\tB", ""], [""]])
        XCTAssertEqual(sheet.columns, 3)
        XCTAssertTrue(DelimitedSheet("", separator: ",").rows.isEmpty)
    }

    func testPreviewLimits() {
        let wide = DelimitedSheet(String(repeating: "a", count: 3_000), separator: ",")
        XCTAssertTrue(wide.clipped)
        XCTAssertEqual(wide.rows[0][0].count, 513)
        let csv = "a,b\nc,d\n"
        XCTAssertFalse(DelimitedSheet(csv, separator: ",", maxRows: 2).clipped)
        let first = DelimitedSheet(csv, separator: ",", maxRows: 1)
        XCTAssertTrue(first.clipped)
        XCTAssertEqual(first.rows, [["a", "b"]])
        let narrow = DelimitedSheet(csv, separator: ",", maxColumns: 1)
        XCTAssertTrue(narrow.clipped)
        XCTAssertEqual(narrow.rows, [["a"], ["c"]])
    }
}
