#!/bin/bash
# Test Generative UI components by injecting messages via the API
# Usage: ./scripts/test-generative-ui.sh <threadId>
#
# 1. Start the dev server: pnpm dev
# 2. Create/open a chat thread, copy its ID from the URL
# 3. Run: bash scripts/test-generative-ui.sh <threadId>

THREAD_ID="${1:?Usage: $0 <threadId>}"
API="http://localhost:24001"

echo "=== Testing Generative UI in thread: $THREAD_ID ==="

# Test 1: widgetRenderer (sandboxed iframe with interactive HTML)
echo ""
echo ">>> Injecting widgetRenderer tool call..."
curl -s -X POST "$API/api/threads/$THREAD_ID/inject-test-message" \
  -H "Content-Type: application/json" \
  -d '{
    "role": "assistant",
    "parts": [
      {
        "type": "text",
        "text": "Here is an interactive binary search visualization:"
      },
      {
        "type": "tool-invocation",
        "toolCallId": "test-widget-001",
        "toolName": "widgetRenderer",
        "state": "output-available",
        "input": {
          "title": "Binary Search Visualization",
          "description": "Interactive step-through of binary search algorithm",
          "html": "<div style=\"padding:20px\"><h2 style=\"color:var(--color-text-primary);margin-bottom:16px\">Binary Search</h2><div id=\"arr\" style=\"display:flex;gap:4px;margin-bottom:16px\"></div><div style=\"display:flex;gap:8px;margin-bottom:12px\"><button onclick=\"step()\" style=\"padding:8px 20px\">Next Step</button><button onclick=\"reset()\" style=\"padding:8px 20px\">Reset</button></div><p id=\"status\" style=\"color:var(--color-text-secondary);font-size:14px\">Click Next Step to begin</p><script>var data=[2,5,8,12,16,23,38,56,72,91];var target=23;var lo=0,hi=data.length-1,mid=-1,found=false;function render(){var c=document.getElementById(\"arr\");c.innerHTML=\"\";data.forEach(function(v,i){var d=document.createElement(\"div\");d.textContent=v;d.style.cssText=\"width:40px;height:40px;display:flex;align-items:center;justify-content:center;border-radius:6px;font-size:14px;font-weight:500;\";if(found&&i===mid){d.style.background=\"var(--color-background-success)\";d.style.color=\"var(--color-text-success)\";d.style.border=\"2px solid var(--color-border-success)\"}else if(i===mid){d.style.background=\"var(--color-background-info)\";d.style.color=\"var(--color-text-info)\";d.style.border=\"2px solid var(--color-border-info)\"}else if(i>=lo&&i<=hi){d.style.background=\"var(--color-background-secondary)\";d.style.border=\"1px solid var(--color-border-tertiary)\";d.style.color=\"var(--color-text-primary)\"}else{d.style.background=\"var(--color-background-tertiary)\";d.style.color=\"var(--color-text-tertiary)\";d.style.border=\"1px solid transparent\";d.style.opacity=\"0.5\"}c.appendChild(d)})}function step(){if(found){document.getElementById(\"status\").textContent=\"Already found! Click Reset.\";return}if(lo>hi){document.getElementById(\"status\").textContent=\"Not found!\";return}mid=Math.floor((lo+hi)/2);if(data[mid]===target){found=true;document.getElementById(\"status\").textContent=\"Found \"+target+\" at index \"+mid+\"!\"}else if(data[mid]<target){document.getElementById(\"status\").textContent=\"data[\"+mid+\"]=\"+data[mid]+\" < \"+target+\", search right half\";lo=mid+1}else{document.getElementById(\"status\").textContent=\"data[\"+mid+\"]=\"+data[mid]+\" > \"+target+\", search left half\";hi=mid-1}render()}function reset(){lo=0;hi=data.length-1;mid=-1;found=false;document.getElementById(\"status\").textContent=\"Click Next Step to begin\";render()}render();</script></div>"
        },
        "output": {}
      }
    ]
  }' | python3 -m json.tool 2>/dev/null || echo "(response)"

# Test 2: pieChart (controlled React component)
echo ""
echo ">>> Injecting pieChart tool call..."
curl -s -X POST "$API/api/threads/$THREAD_ID/inject-test-message" \
  -H "Content-Type: application/json" \
  -d '{
    "role": "assistant",
    "parts": [
      {
        "type": "text",
        "text": "Here is a breakdown of programming language usage:"
      },
      {
        "type": "tool-invocation",
        "toolCallId": "test-pie-001",
        "toolName": "pieChart",
        "state": "output-available",
        "input": {
          "title": "Programming Language Market Share",
          "description": "2024 Developer Survey Results",
          "data": [
            {"label": "TypeScript", "value": 35},
            {"label": "Python", "value": 28},
            {"label": "Rust", "value": 15},
            {"label": "Go", "value": 12},
            {"label": "Others", "value": 10}
          ]
        },
        "output": {}
      }
    ]
  }' | python3 -m json.tool 2>/dev/null || echo "(response)"

# Test 3: barChart (controlled React component)
echo ""
echo ">>> Injecting barChart tool call..."
curl -s -X POST "$API/api/threads/$THREAD_ID/inject-test-message" \
  -H "Content-Type: application/json" \
  -d '{
    "role": "assistant",
    "parts": [
      {
        "type": "text",
        "text": "Here are the quarterly revenue figures:"
      },
      {
        "type": "tool-invocation",
        "toolCallId": "test-bar-001",
        "toolName": "barChart",
        "state": "output-available",
        "input": {
          "title": "Quarterly Revenue",
          "description": "FY2024 Revenue by Quarter (millions USD)",
          "data": [
            {"label": "Q1", "value": 42},
            {"label": "Q2", "value": 58},
            {"label": "Q3", "value": 65},
            {"label": "Q4", "value": 89}
          ]
        },
        "output": {}
      }
    ]
  }' | python3 -m json.tool 2>/dev/null || echo "(response)"

echo ""
echo "=== Done! Check the chat thread in the app ==="
